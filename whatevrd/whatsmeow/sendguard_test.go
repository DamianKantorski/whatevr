// This Source Code Form is subject to the terms of the Mozilla Public
// License, v. 2.0. If a copy of the MPL was not distributed with this
// file, You can obtain one at http://mozilla.org/MPL/2.0/.

package whatsmeow

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	waBinary "go.mau.fi/whatsmeow/binary"
	"go.mau.fi/whatsmeow/store"
	"go.mau.fi/whatsmeow/types"
	"go.mau.fi/whatsmeow/types/events"
	waLog "go.mau.fi/whatsmeow/util/log"
)

// with no socket an allowed stanza fails with ErrNotConnected and a blocked
// one with ErrSendBlocked, so nothing here needs a connection.

var (
	guardOwnPN    = types.JID{User: "1111", Server: types.DefaultUserServer}
	guardOwnLID   = types.JID{User: "2222", Server: types.HiddenUserServer}
	guardFriend   = types.JID{User: "3333", Server: types.DefaultUserServer}
	guardFriendID = types.JID{User: "4444", Server: types.HiddenUserServer}
	guardStranger = types.JID{User: "5555", Server: types.DefaultUserServer}
	guardUnmapped = types.JID{User: "6666", Server: types.HiddenUserServer}
	guardGroup    = types.JID{User: "120363000000000001", Server: types.GroupServer}
)

type lidMap struct {
	store.NoopStore
	pn map[types.JID]types.JID
}

func (l *lidMap) GetPNForLID(_ context.Context, lid types.JID) (types.JID, error) {
	return l.pn[lid.ToNonAD()], nil
}

func (l *lidMap) GetLIDForPN(_ context.Context, pn types.JID) (types.JID, error) {
	for lid, mapped := range l.pn {
		if mapped == pn.ToNonAD() {
			return lid, nil
		}
	}
	return types.EmptyJID, nil
}

func guardedClient(t *testing.T) *Client {
	t.Helper()
	own := guardOwnPN
	cli := NewClient(&store.Device{
		ID:            &own,
		LID:           guardOwnLID,
		PushName:      "me",
		LIDs:          &lidMap{pn: map[types.JID]types.JID{guardFriendID: guardFriend}},
		PrivacyTokens: &store.NoopStore{},
	}, waLog.Noop)
	cli.SendGuard = &SendGuard{Allow: []types.JID{guardFriend}}
	return cli
}

func device(jid types.JID, id uint16) types.JID {
	jid.Device = id
	return jid
}

func checkGuard(t *testing.T, err error, blocked bool) {
	t.Helper()
	switch {
	case blocked && !errors.Is(err, ErrSendBlocked):
		t.Fatalf("expected a block, got %v", err)
	case !blocked && !errors.Is(err, ErrNotConnected):
		t.Fatalf("expected it to reach the socket, got %v", err)
	}
}

func iqSetNode(xmlns string, to types.JID, content ...waBinary.Node) waBinary.Node {
	return waBinary.Node{Tag: "iq", Attrs: waBinary.Attrs{"xmlns": xmlns, "type": "set", "to": to, "id": "1"}, Content: content}
}

func TestSendGuardStanzas(t *testing.T) {
	dm := func(to types.JID, devices ...types.JID) waBinary.Node {
		var tos []waBinary.Node
		for _, d := range devices {
			tos = append(tos, waBinary.Node{Tag: "to", Attrs: waBinary.Attrs{"jid": d}})
		}
		return waBinary.Node{Tag: "message", Attrs: waBinary.Attrs{"to": to, "id": "M", "type": "text"},
			Content: []waBinary.Node{{Tag: "participants", Content: tos}}}
	}
	receipt := func(typ string, to types.JID) waBinary.Node {
		attrs := waBinary.Attrs{"id": "R", "to": to}
		if typ != "" {
			attrs["type"] = typ
		}
		return waBinary.Node{Tag: "receipt", Attrs: attrs}
	}
	patch := waBinary.Node{Tag: "sync", Content: []waBinary.Node{{Tag: "collection",
		Attrs: waBinary.Attrs{"name": "regular_low"}, Content: []waBinary.Node{{Tag: "patch"}}}}}
	fetch := waBinary.Node{Tag: "sync", Content: []waBinary.Node{{Tag: "collection",
		Attrs: waBinary.Attrs{"name": "regular_low"}}}}
	token := func(jid types.JID) waBinary.Node {
		return waBinary.Node{Tag: "tokens", Content: []waBinary.Node{{Tag: "token", Attrs: waBinary.Attrs{"jid": jid}}}}
	}
	mex := func(id string) waBinary.Node {
		return waBinary.Node{Tag: "iq", Attrs: waBinary.Attrs{"xmlns": "w:mex", "type": "get", "id": "1"},
			Content: []waBinary.Node{{Tag: "query", Attrs: waBinary.Attrs{"query_id": id}}}}
	}

	for _, tc := range []struct {
		name    string
		node    waBinary.Node
		blocked bool
	}{
		{"message to a stranger", dm(guardStranger, device(guardStranger, 0)), true},
		{"message to the allowlist", dm(guardFriend, device(guardFriend, 0), device(guardOwnPN, 2)), false},
		{"message to the allowlist by lid", dm(guardFriendID, device(guardFriendID, 0), device(guardOwnLID, 2)), false},
		{"message to an unmapped lid", dm(guardUnmapped, device(guardUnmapped, 0)), true},
		{"message to ourselves", dm(guardOwnLID, device(guardOwnLID, 1)), false},
		{"peer message to our own device", dm(device(guardOwnPN, 0)), false},
		{"allowed dm fanning out to a stranger", dm(guardFriend, device(guardFriend, 0), device(guardStranger, 0)), true},
		{"message to a group", dm(guardGroup), true},
		{"status post", dm(types.StatusBroadcastJID), true},
		{"message with a string jid", waBinary.Node{Tag: "message", Attrs: waBinary.Attrs{"to": "5555@s.whatsapp.net"}}, true},
		{"message with no target", waBinary.Node{Tag: "message", Attrs: waBinary.Attrs{"id": "M"}}, true},
		{"read receipt to a stranger", receipt("read", guardStranger), true},
		{"played receipt to a stranger", receipt("played", guardStranger), true},
		{"read receipt in a group", receipt("read", guardGroup), true},
		{"read receipt to the allowlist", receipt("read", guardFriend), false},
		{"newsletter view receipt", receipt("view", types.JID{User: "1", Server: types.NewsletterServer}), true},
		{"delivery receipt to a stranger", receipt("", guardStranger), false},
		{"retry receipt to a stranger", receipt("retry", guardStranger), false},
		{"inactive receipt to a stranger", receipt("inactive", guardStranger), false},
		{"read-self receipt", receipt("read-self", guardStranger), false},
		{"typing to a stranger", waBinary.Node{Tag: "chatstate", Attrs: waBinary.Attrs{"to": guardStranger}}, true},
		{"typing to the allowlist", waBinary.Node{Tag: "chatstate", Attrs: waBinary.Attrs{"to": guardFriend}}, false},
		{"call to a stranger", waBinary.Node{Tag: "call", Attrs: waBinary.Attrs{"to": guardStranger}}, true},
		{"global presence", waBinary.Node{Tag: "presence", Attrs: waBinary.Attrs{"type": "available"}}, false},
		{"ack", waBinary.Node{Tag: "ack", Attrs: waBinary.Attrs{"to": guardStranger, "class": "message"}}, false},
		{"app state patch", iqSetNode("w:sync:app:state", types.ServerJID, patch), true},
		{"app state fetch", iqSetNode("w:sync:app:state", types.ServerJID, fetch), false},
		{"group change", iqSetNode("w:g2", guardGroup, waBinary.Node{Tag: "subject"}), true},
		{"group create", iqSetNode("w:g2", types.GroupServerJID, waBinary.Node{Tag: "create"}), true},
		{"group info", waBinary.Node{Tag: "iq", Attrs: waBinary.Attrs{"xmlns": "w:g2", "type": "get", "to": guardGroup}}, false},
		{"own picture change", iqSetNode("w:profile:picture", types.ServerJID), true},
		{"block a stranger", iqSetNode("blocklist", types.ServerJID, waBinary.Node{Tag: "item", Attrs: waBinary.Attrs{"jid": guardStranger}}), true},
		{"block the allowlist", iqSetNode("blocklist", types.ServerJID, waBinary.Node{Tag: "item", Attrs: waBinary.Attrs{"jid": guardFriendID}}), false},
		{"privacy setting", iqSetNode("privacy", types.ServerJID, waBinary.Node{Tag: "privacy"}), true},
		{"privacy token for a stranger", iqSetNode("privacy", types.ServerJID, token(guardStranger)), true},
		{"privacy token for the allowlist", iqSetNode("privacy", types.ServerJID, token(guardFriendID)), false},
		{"disappearing default", iqSetNode("disappearing_mode", types.ServerJID), true},
		{"newsletter change", iqSetNode("newsletter", types.ServerJID), true},
		{"contact qr revoke", iqSetNode("w:qr", types.ServerJID), true},
		{"status text", mex(mutationUpdateTextStatus), true},
		{"newsletter follow", mex(mutationFollowNewsletter), true},
		{"newsletter fetch", mex(queryFetchNewsletter), false},
		{"prekey upload", iqSetNode("encrypt", types.ServerJID), false},
		{"passive", iqSetNode("passive", types.ServerJID), false},
		{"media conn", iqSetNode("w:m", types.ServerJID), false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			checkGuard(t, guardedClient(t).sendNode(context.Background(), tc.node), tc.blocked)
		})
	}
}

// the same rules through the library's own builders, so a change upstream in
// how one builds its stanza shows up here.
func TestSendGuardCatchesTheBuilders(t *testing.T) {
	ctx := context.Background()
	cli := guardedClient(t)
	now := time.Now()
	checkGuard(t, cli.MarkRead(ctx, []types.MessageID{"A"}, now, guardStranger, types.EmptyJID), true)
	checkGuard(t, cli.MarkRead(ctx, []types.MessageID{"A"}, now, guardFriend, types.EmptyJID), false)
	checkGuard(t, cli.MarkRead(ctx, []types.MessageID{"A"}, now, guardStranger, types.EmptyJID, types.ReceiptTypePlayed), true)
	checkGuard(t, cli.SendChatPresence(ctx, guardStranger, types.ChatPresenceComposing, types.ChatPresenceMediaText), true)
	checkGuard(t, cli.SendChatPresence(ctx, guardFriendID, types.ChatPresenceComposing, types.ChatPresenceMediaText), false)
	checkGuard(t, cli.SendPresence(ctx, types.PresenceAvailable), false)
	checkGuard(t, cli.SubscribePresence(ctx, guardStranger), false)
	checkGuard(t, cli.RejectCall(ctx, guardStranger, "C"), true)
	checkGuard(t, cli.SetGroupName(ctx, guardGroup, "x"), true)
	_, err := cli.UpdateBlocklist(ctx, guardUnmapped, events.BlocklistChangeActionBlock)
	checkGuard(t, err, true)
	checkGuard(t, cli.SetStatusMessage(ctx, types.SetStatusInput{}), true)
	checkGuard(t, cli.NewsletterSendReaction(ctx, types.JID{User: "1", Server: types.NewsletterServer}, 1, "x", ""), true)
	checkGuard(t, cli.NewsletterMarkViewed(ctx, types.JID{User: "1", Server: types.NewsletterServer}, []types.MessageServerID{1}), true)
	checkGuard(t, cli.SendHistorySyncServerErrorReceipt(ctx, "H", make([]byte, 32)), false)
	_, err = cli.issuePrivacyToken(ctx, guardStranger, now)
	checkGuard(t, err, true)
}

func TestSendGuardPanics(t *testing.T) {
	cli := guardedClient(t)
	cli.SendGuard.Panic = true
	defer func() {
		msg, _ := recover().(string)
		if !strings.Contains(msg, "blocked by send guard: chatstate to 5555@s.whatsapp.net") || !strings.Contains(msg, "<chatstate") {
			t.Fatalf("expected a panic naming the stanza, got %q", msg)
		}
	}()
	_ = cli.SendChatPresence(context.Background(), guardStranger, types.ChatPresencePaused, "")
	t.Fatal("did not panic")
}

func TestNoSendGuardSendsAnything(t *testing.T) {
	cli := guardedClient(t)
	cli.SendGuard = nil
	checkGuard(t, cli.SendChatPresence(context.Background(), guardStranger, types.ChatPresenceComposing, ""), false)
}

func TestSendGuardBeforeLoginStillBlocks(t *testing.T) {
	cli := NewClient(&store.Device{}, waLog.Noop)
	cli.SendGuard = &SendGuard{Allow: []types.JID{guardFriend}}
	checkGuard(t, cli.SendChatPresence(context.Background(), guardStranger, types.ChatPresenceComposing, ""), true)
	checkGuard(t, cli.SendChatPresence(context.Background(), guardFriend, types.ChatPresenceComposing, ""), false)
}
