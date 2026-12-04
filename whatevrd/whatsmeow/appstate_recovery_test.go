// This Source Code Form is subject to the terms of the Mozilla Public
// License, v. 2.0. If a copy of the MPL was not distributed with this
// file, You can obtain one at http://mozilla.org/MPL/2.0/.

package whatsmeow

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"
	"google.golang.org/protobuf/proto"

	"go.mau.fi/whatsmeow/appstate"
	waBinary "go.mau.fi/whatsmeow/binary"
	"go.mau.fi/whatsmeow/proto/waE2E"
	"go.mau.fi/whatsmeow/proto/waServerSync"
	"go.mau.fi/whatsmeow/socket"
	"go.mau.fi/whatsmeow/store"
	"go.mau.fi/whatsmeow/types"
	"go.mau.fi/whatsmeow/util/keys"
	waLog "go.mau.fi/whatsmeow/util/log"
)

type recoverySteps struct {
	mu    sync.Mutex
	steps map[appstate.WAPatchName]AppStateRecoveryStep
	saved chan AppStateRecoveryStep
}

func (r *recoverySteps) recovery() *AppStateRecovery {
	return &AppStateRecovery{
		LoadStep: func(_ context.Context, name appstate.WAPatchName) (AppStateRecoveryStep, error) {
			r.mu.Lock()
			defer r.mu.Unlock()
			return r.steps[name], nil
		},
		SaveStep: func(_ context.Context, name appstate.WAPatchName, step AppStateRecoveryStep) error {
			r.mu.Lock()
			r.steps[name] = step
			r.mu.Unlock()
			select {
			case r.saved <- step:
			default:
			}
			return nil
		},
	}
}

func (r *recoverySteps) get(name appstate.WAPatchName) AppStateRecoveryStep {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.steps[name]
}

type anyAppStateKey struct{ store.NoopStore }

func (*anyAppStateKey) GetAppStateSyncKey(context.Context, []byte) (*store.AppStateSyncKey, error) {
	return &store.AppStateSyncKey{Data: make([]byte, 32)}, nil
}

// liveSocket is a noise socket over a websocket that swallows every frame, so
// writes succeed and the test answers through SentNodeHandler.
func liveSocket(t *testing.T) *socket.NoiseSocket {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := websocket.Accept(w, r, &websocket.AcceptOptions{InsecureSkipVerify: true})
		if err != nil {
			return
		}
		for {
			if _, _, err = conn.Read(r.Context()); err != nil {
				return
			}
		}
	}))
	t.Cleanup(srv.Close)
	fs := socket.NewFrameSocket(waLog.Noop, http.DefaultClient)
	fs.URL = "ws" + strings.TrimPrefix(srv.URL, "http")
	if err := fs.Connect(t.Context()); err != nil {
		t.Fatalf("failed to connect: %v", err)
	}
	nh := socket.NewNoiseHandshake()
	nh.Start(socket.NoiseStartPattern, nil)
	ns, err := nh.Finish(fs, func(context.Context, []byte) {}, func(context.Context, *socket.NoiseSocket, bool) {})
	if err != nil {
		t.Fatalf("failed to build noise socket: %v", err)
	}
	t.Cleanup(func() { ns.Stop(true, false) })
	return ns
}

type recoveryWire struct {
	mu         sync.Mutex
	iqs        []*waBinary.Node
	messages   []*waBinary.Node
	plaintexts []*waE2E.Message
}

func (w *recoveryWire) counts() (iqs, messages int) {
	w.mu.Lock()
	defer w.mu.Unlock()
	return len(w.iqs), len(w.messages)
}

// recoveryClient fails every iq and acks every message, and has a signal
// session with our own phone so a peer message can be encrypted.
func recoveryClient(t *testing.T) (*Client, *recoverySteps, *recoveryWire) {
	t.Helper()
	mem := newMemStore()
	own := guardOwnPN
	dev := &store.Device{ID: &own, LID: guardOwnLID, IdentityKey: keys.NewKeyPair(), RegistrationID: 1, PushName: "me"}
	dev.SetAllStores(&store.NoopStore{})
	dev.Identities, dev.Sessions, dev.PreKeys, dev.SenderKeys = mem, mem, mem, mem
	dev.AppStateKeys = &anyAppStateKey{}
	dev.LIDs = &lidMap{pn: map[types.JID]types.JID{guardOwnLID: guardOwnPN}}
	cli := NewClient(dev, waLog.Noop)
	if _, _, err := cli.encryptMessageForDevice(t.Context(), []byte("x"), guardOwnLID, bundleFor(t), nil, nil); err != nil {
		t.Fatalf("failed to set up a session with our phone: %v", err)
	}
	cli.socket = liveSocket(t)

	wire := &recoveryWire{}
	cli.EncryptedPayloadHandler = func(_ context.Context, p EncryptedPayload) {
		var msg waE2E.Message
		if err := proto.Unmarshal(p.Plaintext, &msg); err != nil {
			t.Errorf("peer plaintext is not a message: %v", err)
		}
		wire.mu.Lock()
		wire.plaintexts = append(wire.plaintexts, &msg)
		wire.mu.Unlock()
	}
	cli.SentNodeHandler = func(ctx context.Context, sent SentNode) {
		id, _ := sent.Node.Attrs["id"].(string)
		wire.mu.Lock()
		switch sent.Node.Tag {
		case "iq":
			wire.iqs = append(wire.iqs, sent.Node)
			wire.mu.Unlock()
			cli.receiveResponse(ctx, &waBinary.Node{Tag: "iq", Attrs: waBinary.Attrs{"id": id, "type": "error"},
				Content: []waBinary.Node{{Tag: "error", Attrs: waBinary.Attrs{"code": "500", "text": "test"}}}})
		case "message":
			wire.messages = append(wire.messages, sent.Node)
			wire.mu.Unlock()
			cli.receiveResponse(ctx, &waBinary.Node{Tag: "ack", Attrs: waBinary.Attrs{"id": id, "class": "message", "t": "1700000000"}})
		default:
			wire.mu.Unlock()
		}
	}
	steps := &recoverySteps{steps: map[appstate.WAPatchName]AppStateRecoveryStep{}, saved: make(chan AppStateRecoveryStep, 8)}
	cli.AppStateRecovery = steps.recovery()
	return cli, steps, wire
}

func TestAppStateRecoveryTriesAFullSyncThenThePhoneThenWaits(t *testing.T) {
	ctx := t.Context()
	cli, steps, wire := recoveryClient(t)
	name := appstate.WAPatchRegularHigh

	cli.recoverAppState(ctx, name)
	if got := steps.get(name); got != AppStateFullSyncTried {
		t.Fatalf("expected the full sync step, got %d", got)
	}
	if len(wire.iqs) != 1 {
		t.Fatalf("expected one full sync iq, got %d", len(wire.iqs))
	}
	collection := wire.iqs[0].GetChildByTag("sync", "collection")
	if collection.Attrs["name"] != string(name) || collection.Attrs["return_snapshot"] != true {
		t.Fatalf("the iq is not a full sync of %s: %s", name, wire.iqs[0])
	}

	cli.recoverAppState(ctx, name)
	if got := steps.get(name); got != AppStateRecoveryRequested {
		t.Fatalf("expected the phone to be asked, got step %d", got)
	}
	if len(wire.messages) != 1 || wire.messages[0].Attrs["category"] != "peer" {
		t.Fatalf("expected one peer message, got %v", wire.messages)
	}
	req := wire.plaintexts[len(wire.plaintexts)-1].GetProtocolMessage().GetPeerDataOperationRequestMessage()
	if req.GetPeerDataOperationRequestType() != waE2E.PeerDataOperationRequestType_COMPANION_SYNCD_SNAPSHOT_FATAL_RECOVERY ||
		req.GetSyncdCollectionFatalRecoveryRequest().GetCollectionName() != string(name) {
		t.Fatalf("the peer message is not a recovery request for %s: %v", name, req)
	}

	cli.recoverAppState(ctx, name)
	if iqs, messages := wire.counts(); iqs != 1 || messages != 1 || steps.get(name) != AppStateRecoveryRequested {
		t.Fatalf("expected it to wait on the phone, got %d iqs, %d messages, step %d", iqs, messages, steps.get(name))
	}
	for _, msg := range wire.plaintexts {
		if msg.GetProtocolMessage().GetAppStateFatalExceptionNotification() != nil {
			t.Fatal("sent the fatal reset, which unlinks every device")
		}
	}
}

func TestAppStateRecoveryStartsOnAPatchThatFailsToVerify(t *testing.T) {
	cli, steps, wire := recoveryClient(t)
	name := appstate.WAPatchRegularLow
	bad := &appstate.PatchList{Name: name, Patches: []*waServerSync.SyncdPatch{{
		Version:     &waServerSync.SyncdVersion{Version: proto.Uint64(2)},
		KeyID:       &waServerSync.KeyId{ID: []byte("k")},
		SnapshotMAC: make([]byte, 32),
		PatchMAC:    make([]byte, 32),
	}}}
	if _, err := cli.applyAppStatePatches(t.Context(), name, appstate.HashState{Version: 1}, bad, false, nil); err == nil {
		t.Fatal("expected the bad patch to fail")
	}
	select {
	case step := <-steps.saved:
		if step != AppStateFullSyncTried {
			t.Fatalf("expected a full sync, got step %d", step)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("recovery never started")
	}
	cli.appStateRecoveryLock.Lock()
	defer cli.appStateRecoveryLock.Unlock()
	if iqs, _ := wire.counts(); iqs != 1 {
		t.Fatalf("expected one full sync iq, got %d", iqs)
	}
}

func TestAppStateRecoveryEndsWhenAFullSyncWorks(t *testing.T) {
	cli, steps, _ := recoveryClient(t)
	steps.steps[appstate.WAPatchCriticalBlock] = AppStateRecoveryRequested
	cli.markAppStateHealthy(t.Context(), appstate.WAPatchCriticalBlock)
	if got := steps.get(appstate.WAPatchCriticalBlock); got != AppStateHealthy {
		t.Fatalf("expected healthy, got %d", got)
	}
}

func TestNoAppStateRecoveryLeavesErrorsAlone(t *testing.T) {
	cli, _, wire := recoveryClient(t)
	cli.AppStateRecovery = nil
	bad := &appstate.PatchList{Name: appstate.WAPatchRegularLow, Patches: []*waServerSync.SyncdPatch{{
		Version: &waServerSync.SyncdVersion{Version: proto.Uint64(2)},
		KeyID:   &waServerSync.KeyId{ID: []byte("k")},
	}}}
	_, _ = cli.applyAppStatePatches(t.Context(), appstate.WAPatchRegularLow, appstate.HashState{Version: 1}, bad, false, nil)
	cli.markAppStateHealthy(t.Context(), appstate.WAPatchRegularLow)
	time.Sleep(50 * time.Millisecond)
	if iqs, messages := wire.counts(); iqs != 0 || messages != 0 {
		t.Fatalf("expected nothing sent, got %d iqs and %d messages", iqs, messages)
	}
}
