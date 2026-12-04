// This Source Code Form is subject to the terms of the Mozilla Public
// License, v. 2.0. If a copy of the MPL was not distributed with this
// file, You can obtain one at http://mozilla.org/MPL/2.0/.

package whatsmeow

import (
	"context"
	"io"

	waBinary "go.mau.fi/whatsmeow/binary"
	"go.mau.fi/whatsmeow/proto/waE2E"
	"go.mau.fi/whatsmeow/types"
)

// hooks on the spots where the wire bytes and plaintexts still exist. the
// receive side is ported from hypermeow (polymorfa/hypermeow #3 and #5).
// every handler runs inline on the goroutine doing the work, so a slow one
// slows that path. byte slices are only valid during the call: copy to keep.

// RawNodeHandler sees every inbound stanza after decoding, before dispatch or
// iq matching. drop=true ends it there and a non-nil modified replaces it.
// getting either wrong breaks signal sessions, iq matching and app state.
type RawNodeHandler func(ctx context.Context, raw RawNode) (modified *waBinary.Node, drop bool)

// RawNode is taken by value: a pointer escapes through the call and costs an
// allocation per stanza.
type RawNode struct {
	Node *waBinary.Node
	// Frame is after noise and decompression, before parsing. a re-encode of
	// Node can differ from it and still be valid, so this is the only exact copy.
	Frame []byte
}

// SentNodeHandler sees every outgoing stanza before it goes on the socket. it
// fires before the write so a reply can never be seen ahead of its request.
// it cannot change or stop the send.
type SentNodeHandler func(ctx context.Context, sent SentNode)

type SentNode struct {
	Node *waBinary.Node
	// Frame is the marshaled stanza in the same form as RawNode.Frame.
	Frame []byte
}

// DecryptedPayloadHandler sees every <enc> this library decrypts, before
// anything parses it. decryption spends the ratchet, so a payload that then
// fails to parse is gone for good unless it was caught here. it fires once
// per decrypted <enc> in stanza order and never for a failed decryption.
type DecryptedPayloadHandler func(ctx context.Context, payload DecryptedPayload)

type DecryptedPayload struct {
	Info *types.MessageInfo
	// Node is the <message> stanza and ChildIndex the position of the <enc>
	// among all its children, not just the <enc> ones.
	Node       *waBinary.Node
	ChildIndex int
	// EncType is pkmsg, msg, skmsg or msmsg.
	EncType string
	// Plaintext is unpadded, unless the padding was bad, then it is the raw
	// signal output since there is nothing else.
	Plaintext []byte
}

// EncryptedPayloadHandler sees every plaintext this library encrypts, once per
// recipient device (or once per group for skmsg), with what it became.
type EncryptedPayloadHandler func(ctx context.Context, payload EncryptedPayload)

type EncryptedPayload struct {
	// To is the device for pkmsg and msg, the group for skmsg.
	To      types.JID
	EncType string
	// Plaintext is before padding, the same form DecryptedPayload has.
	Plaintext []byte
	// Ciphertext is the <enc> content, which ties this to its SentNode.
	Ciphertext []byte
}

// SentMessageHandler sees every message SendMessage got the server to take,
// as it went out, secret included, once the server acked it. nothing else
// tells the app what this device sent: the server does not echo it back.
type SentMessageHandler func(ctx context.Context, to types.JID, message *waE2E.Message, resp SendResponse)

// DecryptedMediaHandler sees media once it decrypted and its hash checked
// out. Data is set for the Download* calls, File and Size for Download*ToFile.
type DecryptedMediaHandler func(ctx context.Context, media DecryptedMedia)

type DecryptedMedia struct {
	DirectPath string
	MediaType  MediaType
	FileSHA256 []byte
	Data       []byte
	// File is an io.ReaderAt so reading it leaves the caller's offset alone.
	File io.ReaderAt
	Size int64
}

// the notify helpers miss the inliner, so call sites check the handler first
// and an unset hook costs a compare instead of a call.

func (cli *Client) notifyDecryptedPayload(ctx context.Context, info *types.MessageInfo, node *waBinary.Node, childIndex int, encType string, plaintext []byte) {
	if h := cli.DecryptedPayloadHandler; h != nil {
		h(ctx, DecryptedPayload{Info: info, Node: node, ChildIndex: childIndex, EncType: encType, Plaintext: plaintext})
	}
}

func (cli *Client) notifyEncryptedPayload(ctx context.Context, to types.JID, encType string, plaintext, ciphertext []byte) {
	if h := cli.EncryptedPayloadHandler; h != nil {
		h(ctx, EncryptedPayload{To: to, EncType: encType, Plaintext: plaintext, Ciphertext: ciphertext})
	}
}

func (cli *Client) notifyDecryptedMediaFile(ctx context.Context, directPath string, mediaType MediaType, fileSHA256 []byte, file File) {
	h := cli.DecryptedMediaHandler
	if h == nil {
		return
	}
	stat, err := file.Stat()
	if err != nil {
		cli.Log.Warnf("Failed to stat downloaded media for DecryptedMediaHandler: %v", err)
		return
	}
	h(ctx, DecryptedMedia{DirectPath: directPath, MediaType: mediaType, FileSHA256: fileSHA256, File: file, Size: stat.Size()})
}
