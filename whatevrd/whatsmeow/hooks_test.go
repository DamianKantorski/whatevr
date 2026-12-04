// This Source Code Form is subject to the terms of the Mozilla Public
// License, v. 2.0. If a copy of the MPL was not distributed with this
// file, You can obtain one at http://mozilla.org/MPL/2.0/.

package whatsmeow

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"errors"
	"maps"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"go.mau.fi/libsignal/ecc"
	"go.mau.fi/libsignal/keys/identity"
	"go.mau.fi/libsignal/keys/prekey"
	"go.mau.fi/libsignal/protocol"
	"go.mau.fi/libsignal/util/optional"
	"google.golang.org/protobuf/proto"

	waBinary "go.mau.fi/whatsmeow/binary"
	"go.mau.fi/whatsmeow/proto/waE2E"
	"go.mau.fi/whatsmeow/socket"
	"go.mau.fi/whatsmeow/store"
	"go.mau.fi/whatsmeow/types"
	"go.mau.fi/whatsmeow/util/cbcutil"
	"go.mau.fi/whatsmeow/util/keys"
	waLog "go.mau.fi/whatsmeow/util/log"
)

func testClient(t *testing.T) *Client {
	t.Helper()
	return NewClient(&store.Device{}, waLog.Noop)
}

func marshaled(t testing.TB, node waBinary.Node) []byte {
	t.Helper()
	data, err := waBinary.Marshal(node)
	if err != nil {
		t.Fatalf("failed to marshal fixture: %v", err)
	}
	return data
}

var receiptNode = waBinary.Node{Tag: "receipt", Attrs: waBinary.Attrs{"id": "ABCD1234", "type": "read"}}

func TestRawNodeHandlerGetsTheBytesTheNodeWasDecodedFrom(t *testing.T) {
	cli := testClient(t)
	data := marshaled(t, receiptNode)
	var got *waBinary.Node
	var frame []byte
	cli.RawNodeHandler = func(_ context.Context, raw RawNode) (*waBinary.Node, bool) {
		got, frame = raw.Node, bytes.Clone(raw.Frame)
		return nil, true
	}
	cli.handleFrame(context.Background(), data, make(chan *waBinary.Node, 1))

	if got == nil || got.Tag != "receipt" {
		t.Fatalf("unexpected node: %v", got)
	}
	// the format byte is gone, which is exactly what Unpack hands the decoder
	if !bytes.Equal(frame, data[1:]) {
		t.Fatalf("frame is not the decoded buffer:\n got %x\nwant %x", frame, data[1:])
	}
}

func TestRawNodeHandlerCanDropAndReplace(t *testing.T) {
	data := marshaled(t, receiptNode)

	cli := testClient(t)
	queue := make(chan *waBinary.Node, 1)
	cli.RawNodeHandler = func(context.Context, RawNode) (*waBinary.Node, bool) { return nil, true }
	cli.handleFrame(context.Background(), data, queue)
	if len(queue) != 0 {
		t.Fatal("a dropped node still reached the queue")
	}

	cli.RawNodeHandler = func(context.Context, RawNode) (*waBinary.Node, bool) {
		return &waBinary.Node{Tag: "notification", Attrs: waBinary.Attrs{}}, false
	}
	cli.handleFrame(context.Background(), data, queue)
	select {
	case queued := <-queue:
		if queued.Tag != "notification" {
			t.Fatalf("the replacement did not reach the queue: %s", queued.Tag)
		}
	default:
		t.Fatal("nothing reached the queue")
	}
}

func TestNoRawNodeHandlerLeavesDispatchAlone(t *testing.T) {
	cli := testClient(t)
	queue := make(chan *waBinary.Node, 1)
	cli.handleFrame(context.Background(), marshaled(t, receiptNode), queue)
	if len(queue) != 1 {
		t.Fatal("the node did not reach the queue with no handler set")
	}
}

// offlineSocket is a real noise socket over a frame socket that never
// connected, so a send gets as far as the wire and fails there.
func offlineSocket(t *testing.T) *socket.NoiseSocket {
	t.Helper()
	nh := socket.NewNoiseHandshake()
	nh.Start(socket.NoiseStartPattern, nil)
	ns, err := nh.Finish(socket.NewFrameSocket(waLog.Noop, http.DefaultClient), func(context.Context, []byte) {}, func(context.Context, *socket.NoiseSocket, bool) {})
	if err != nil {
		t.Fatalf("failed to build noise socket: %v", err)
	}
	return ns
}

func TestSentNodeHandlerSeesTheStanzaAndItsBytesBeforeTheWrite(t *testing.T) {
	cli := testClient(t)
	cli.socket = offlineSocket(t)
	var got []SentNode
	cli.SentNodeHandler = func(_ context.Context, sent SentNode) {
		got = append(got, SentNode{Node: sent.Node, Frame: bytes.Clone(sent.Frame)})
	}
	err := cli.sendNode(context.Background(), receiptNode)
	if !errors.Is(err, socket.ErrSocketClosed) {
		t.Fatalf("expected the write to fail on the closed socket, got %v", err)
	}
	if len(got) != 1 {
		t.Fatalf("expected one sent node, got %d", len(got))
	}
	if got[0].Node.Tag != "receipt" || got[0].Node.Attrs["id"] != "ABCD1234" {
		t.Fatalf("unexpected node: %v", got[0].Node)
	}
	// same form as RawNode.Frame: a recorded send replays through Unmarshal.
	// attributes go out in map order, so compare what it decodes to.
	back, err := waBinary.Unmarshal(got[0].Frame)
	if err != nil {
		t.Fatalf("frame does not decode: %v", err)
	}
	if back.Tag != receiptNode.Tag || !maps.Equal(back.Attrs, receiptNode.Attrs) {
		t.Fatalf("frame is not the sent stanza: %v", back)
	}
}

func TestSentNodeHandlerStaysQuietWithNoSocket(t *testing.T) {
	cli := testClient(t)
	cli.SentNodeHandler = func(context.Context, SentNode) { t.Error("fired for a stanza that never reached a socket") }
	if err := cli.sendNode(context.Background(), receiptNode); !errors.Is(err, ErrNotConnected) {
		t.Fatalf("expected ErrNotConnected, got %v", err)
	}
}

// bufferedPlaintext hands back a plaintext from the event buffer, which
// bufferedDecrypt consults before signal, so no session pair is needed.
type bufferedPlaintext struct {
	store.NoopStore
	plaintext []byte
}

func (b *bufferedPlaintext) GetBufferedEvent(context.Context, [32]byte) (*store.BufferedEvent, error) {
	return &store.BufferedEvent{Plaintext: b.plaintext, InsertTime: time.Now()}, nil
}

func (b *bufferedPlaintext) ClearBufferedEventPlaintext(context.Context, [32]byte) error { return nil }

func (b *bufferedPlaintext) DeleteOldBufferedHashes(context.Context) error { return nil }

type failingBuffer struct{ store.NoopStore }

func (*failingBuffer) GetBufferedEvent(context.Context, [32]byte) (*store.BufferedEvent, error) {
	return nil, errors.New("no buffered event and no session")
}

// signalCiphertext only has to parse: decryptDM parses before the buffer.
func signalCiphertext(t *testing.T) []byte {
	t.Helper()
	ratchet, _ := ecc.GenerateKeyPair()
	sender, _ := ecc.GenerateKeyPair()
	receiver, _ := ecc.GenerateKeyPair()
	msg, err := protocol.NewSignalMessage(
		3, 0, 0, make([]byte, 32), ratchet.PublicKey(), []byte("ciphertext"),
		identity.NewKey(sender.PublicKey()), identity.NewKey(receiver.PublicKey()),
		pbSerializer.SignalMessage,
	)
	if err != nil {
		t.Fatalf("failed to build signal message: %v", err)
	}
	return msg.Serialize()
}

func encNode(t *testing.T) waBinary.Node {
	t.Helper()
	return waBinary.Node{Tag: "enc", Attrs: waBinary.Attrs{"type": "msg", "v": "2"}, Content: signalCiphertext(t)}
}

func decryptFixture(t *testing.T, buffered []byte, children ...waBinary.Node) (*Client, *types.MessageInfo, *waBinary.Node) {
	t.Helper()
	cli := testClient(t)
	cli.EnableDecryptedEventBuffer = true
	cli.Store.EventBuffer = &bufferedPlaintext{plaintext: buffered}
	node := &waBinary.Node{Tag: "message", Attrs: waBinary.Attrs{"id": "ABCD1234"}, Content: children}
	// a lid sender skips the pn to lid lookup, which needs a store
	sender := types.JID{User: "1234", Server: types.HiddenUserServer}
	info := &types.MessageInfo{
		ID:            "ABCD1234",
		MessageSource: types.MessageSource{Sender: sender, Chat: sender},
		Timestamp:     time.Now(),
	}
	return cli, info, node
}

func padded(plaintext []byte) []byte {
	return append(bytes.Clone(plaintext), 4, 4, 4, 4)
}

func TestDecryptedPayloadHandlerGetsPlaintextsTheLibraryCannotParse(t *testing.T) {
	cli, info, node := decryptFixture(t, padded([]byte("not-a-protobuf")), encNode(t))
	var seen []DecryptedPayload
	cli.DecryptedPayloadHandler = func(_ context.Context, p DecryptedPayload) {
		p.Plaintext = bytes.Clone(p.Plaintext)
		seen = append(seen, p)
	}
	cli.decryptMessages(context.Background(), info, node)

	if len(seen) != 1 {
		t.Fatalf("expected one payload, got %d", len(seen))
	}
	p := seen[0]
	if string(p.Plaintext) != "not-a-protobuf" || p.EncType != "msg" || p.ChildIndex != 0 {
		t.Fatalf("unexpected payload: %q %s %d", p.Plaintext, p.EncType, p.ChildIndex)
	}
	if p.Info.ID != "ABCD1234" || p.Node.Tag != "message" {
		t.Fatal("the payload lost its message")
	}
}

func TestChildIndexCountsEveryChild(t *testing.T) {
	cli, info, node := decryptFixture(t, padded([]byte("not-a-protobuf")),
		waBinary.Node{Tag: "participants"}, encNode(t),
		waBinary.Node{Tag: "device-identity"}, encNode(t),
	)
	var indices []int
	cli.DecryptedPayloadHandler = func(_ context.Context, p DecryptedPayload) { indices = append(indices, p.ChildIndex) }
	cli.decryptMessages(context.Background(), info, node)
	if len(indices) != 2 || indices[0] != 1 || indices[1] != 3 {
		t.Fatalf("indices do not address the <enc> children: %v", indices)
	}
}

func TestBadPaddingStillReachesTheHook(t *testing.T) {
	// claims more padding than there is, so unpadding refuses it
	raw := []byte{'a', 'b', 0x7f}
	cli, info, node := decryptFixture(t, raw, encNode(t))
	var seen [][]byte
	cli.DecryptedPayloadHandler = func(_ context.Context, p DecryptedPayload) { seen = append(seen, bytes.Clone(p.Plaintext)) }
	cli.decryptMessages(context.Background(), info, node)
	if len(seen) != 1 || !bytes.Equal(seen[0], raw) {
		t.Fatalf("the raw signal output did not reach the hook: %q", seen)
	}
}

func TestNothingReachesTheHookWhenDecryptionFails(t *testing.T) {
	cli, info, node := decryptFixture(t, nil, encNode(t))
	cli.Store.EventBuffer = &failingBuffer{}
	cli.DecryptedPayloadHandler = func(context.Context, DecryptedPayload) { t.Error("fired with no plaintext") }
	cli.decryptMessages(context.Background(), info, node)
}

func TestThePhoneRerequestIsCancelledBeforeTheHook(t *testing.T) {
	cli, info, node := decryptFixture(t, padded([]byte("not-a-protobuf")), encNode(t))
	cli.AutomaticMessageRerequestFromPhone = true
	cancelled := false
	cli.pendingPhoneRerequestsLock.Lock()
	cli.pendingPhoneRerequests[info.ID] = func() { cancelled = true }
	cli.pendingPhoneRerequestsLock.Unlock()
	cli.DecryptedPayloadHandler = func(context.Context, DecryptedPayload) {
		if !cancelled {
			t.Error("the hook ran with the rerequest still pending")
		}
	}
	cli.decryptMessages(context.Background(), info, node)
	if !cancelled {
		t.Fatal("the rerequest was never cancelled")
	}
}

// memStore keeps the signal state an encryption needs.
type memStore struct {
	store.NoopStore
	mu         sync.Mutex
	sessions   map[string][]byte
	senderKeys map[string][]byte
}

func newMemStore() *memStore {
	return &memStore{sessions: map[string][]byte{}, senderKeys: map[string][]byte{}}
}

func (m *memStore) PutIdentity(context.Context, string, [32]byte) error { return nil }

func (m *memStore) IsTrustedIdentity(context.Context, string, [32]byte) (bool, error) {
	return true, nil
}

func (m *memStore) GetSession(_ context.Context, address string) ([]byte, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.sessions[address], nil
}

func (m *memStore) HasSession(_ context.Context, address string) (bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	_, ok := m.sessions[address]
	return ok, nil
}

func (m *memStore) PutSession(_ context.Context, address string, session []byte) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.sessions[address] = session
	return nil
}

func (m *memStore) PutSenderKey(_ context.Context, group, user string, session []byte) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.senderKeys[group+"|"+user] = session
	return nil
}

func (m *memStore) GetSenderKey(_ context.Context, group, user string) ([]byte, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.senderKeys[group+"|"+user], nil
}

func signalClient(t *testing.T) *Client {
	t.Helper()
	mem := newMemStore()
	own := types.JID{User: "1111", Server: types.DefaultUserServer}
	lid := types.JID{User: "2222", Server: types.HiddenUserServer}
	return NewClient(&store.Device{
		ID: &own, LID: lid, IdentityKey: keys.NewKeyPair(), RegistrationID: 1,
		Identities: mem, Sessions: mem, SenderKeys: mem, PreKeys: mem, LIDs: mem,
	}, waLog.Noop)
}

func bundleFor(t *testing.T) *prekey.Bundle {
	t.Helper()
	ident := keys.NewKeyPair()
	signed := ident.CreateSignedPreKey(1)
	one := keys.NewPreKey(2)
	return prekey.NewBundle(7, 0, optional.NewOptionalUint32(one.KeyID), signed.KeyID,
		ecc.NewDjbECPublicKey(*one.Pub), ecc.NewDjbECPublicKey(*signed.Pub), *signed.Signature,
		identity.NewKey(ecc.NewDjbECPublicKey(*ident.Pub)))
}

func TestEncryptedPayloadHandlerTiesThePlaintextToItsEnc(t *testing.T) {
	cli := signalClient(t)
	var seen []EncryptedPayload
	cli.EncryptedPayloadHandler = func(_ context.Context, p EncryptedPayload) {
		p.Plaintext, p.Ciphertext = bytes.Clone(p.Plaintext), bytes.Clone(p.Ciphertext)
		seen = append(seen, p)
	}
	to := types.JID{User: "3333", Server: types.HiddenUserServer, Device: 4}
	enc, _, err := cli.encryptMessageForDevice(context.Background(), []byte("hello"), to, bundleFor(t), nil, nil)
	if err != nil {
		t.Fatalf("encrypt: %v", err)
	}
	if len(seen) != 1 {
		t.Fatalf("expected one payload, got %d", len(seen))
	}
	p := seen[0]
	if p.To != to || p.EncType != "pkmsg" || string(p.Plaintext) != "hello" {
		t.Fatalf("unexpected payload: %s %s %q", p.To, p.EncType, p.Plaintext)
	}
	if !bytes.Equal(p.Ciphertext, enc.Content.([]byte)) {
		t.Fatal("the ciphertext is not the <enc> content")
	}
}

func TestEncryptedPayloadHandlerSeesTheGroupPlaintext(t *testing.T) {
	cli := signalClient(t)
	var seen []EncryptedPayload
	cli.EncryptedPayloadHandler = func(_ context.Context, p EncryptedPayload) {
		p.Plaintext, p.Ciphertext = bytes.Clone(p.Plaintext), bytes.Clone(p.Ciphertext)
		seen = append(seen, p)
	}
	// stops at the missing socket, after the group encryption
	sentAny := false
	cli.SentNodeHandler = func(context.Context, SentNode) { sentAny = true }
	group := types.JID{User: "120363000000000000", Server: types.GroupServer}
	msg := &waE2E.Message{Conversation: proto.String("hi group")}
	_, _, err := cli.sendGroup(context.Background(), *cli.Store.ID, group, nil, "ABCD", msg, &MessageDebugTimings{}, nodeExtraParams{})
	if !errors.Is(err, ErrNotConnected) {
		t.Fatalf("expected ErrNotConnected, got %v", err)
	}
	if sentAny {
		t.Fatal("a stanza was reported sent with no socket")
	}
	if len(seen) != 1 || seen[0].EncType != "skmsg" || seen[0].To != group {
		t.Fatalf("unexpected payloads: %+v", seen)
	}
	want, _ := proto.Marshal(msg)
	if !bytes.Equal(seen[0].Plaintext, want) {
		t.Fatal("the plaintext is not the marshaled message")
	}
}

// mediaServer hosts one encrypted blob and points cli's media conn at it.
func mediaServer(t *testing.T, cli *Client, plaintext []byte, mediaType MediaType) (directPath string, mediaKey, encSHA, fileSHA []byte) {
	t.Helper()
	mediaKey = bytes.Repeat([]byte{9}, 32)
	iv, cipherKey, macKey, _ := getMediaKeys(mediaKey, mediaType)
	ciphertext, err := cbcutil.Encrypt(cipherKey, iv, plaintext)
	if err != nil {
		t.Fatal(err)
	}
	h := hmac.New(sha256.New, macKey)
	h.Write(iv)
	h.Write(ciphertext)
	blob := append(ciphertext, h.Sum(nil)[:mediaHMACLength]...)
	encSum, fileSum := sha256.Sum256(blob), sha256.Sum256(plaintext)

	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write(blob) }))
	t.Cleanup(srv.Close)
	cli.SetMediaHTTPClient(srv.Client())
	cli.mediaConnCache = &MediaConn{TTL: 3600, FetchedAt: time.Now(), Hosts: []MediaConnHost{{Hostname: strings.TrimPrefix(srv.URL, "https://")}}}
	return "/v/t62/blob?ccb=1", mediaKey, encSum[:], fileSum[:]
}

func TestDecryptedMediaHandlerGetsTheBytes(t *testing.T) {
	cli := testClient(t)
	plaintext := []byte("a picture, honest")
	path, key, encSHA, fileSHA := mediaServer(t, cli, plaintext, MediaImage)
	var seen []DecryptedMedia
	cli.DecryptedMediaHandler = func(_ context.Context, m DecryptedMedia) {
		m.Data = bytes.Clone(m.Data)
		seen = append(seen, m)
	}
	data, err := cli.DownloadMediaWithPath(context.Background(), path, encSHA, fileSHA, key, MediaImage, "", false)
	if err != nil {
		t.Fatalf("download: %v", err)
	}
	if len(seen) != 1 || !bytes.Equal(seen[0].Data, data) || !bytes.Equal(seen[0].Data, plaintext) {
		t.Fatalf("unexpected media: %+v", seen)
	}
	if seen[0].DirectPath != path || seen[0].MediaType != MediaImage || seen[0].File != nil {
		t.Fatalf("unexpected media fields: %+v", seen[0])
	}
}

func TestDecryptedMediaHandlerReadsAFileWithoutMovingIt(t *testing.T) {
	cli := testClient(t)
	plaintext := []byte("a longer video, also honest")
	path, key, encSHA, fileSHA := mediaServer(t, cli, plaintext, MediaVideo)
	file, err := os.CreateTemp(t.TempDir(), "media")
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	var got []byte
	cli.DecryptedMediaHandler = func(_ context.Context, m DecryptedMedia) {
		got = make([]byte, m.Size)
		if _, err := m.File.ReadAt(got, 0); err != nil {
			t.Errorf("read: %v", err)
		}
	}
	if err = cli.DownloadMediaWithPathToFile(context.Background(), path, encSHA, fileSHA, key, MediaVideo, "", false, file); err != nil {
		t.Fatalf("download: %v", err)
	}
	if !bytes.Equal(got, plaintext) {
		t.Fatalf("hook read %q", got)
	}
}

func TestDecryptedMediaHandlerStaysQuietOnABadHash(t *testing.T) {
	cli := testClient(t)
	path, key, encSHA, _ := mediaServer(t, cli, []byte("x"), MediaImage)
	cli.DecryptedMediaHandler = func(context.Context, DecryptedMedia) { t.Error("fired for media that failed its hash") }
	_, err := cli.DownloadMediaWithPath(context.Background(), path, encSHA, make([]byte, 32), key, MediaImage, "", false)
	if !errors.Is(err, ErrInvalidMediaSHA256) {
		t.Fatalf("expected ErrInvalidMediaSHA256, got %v", err)
	}
}
