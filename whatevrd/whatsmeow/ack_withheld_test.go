// This Source Code Form is subject to the terms of the Mozilla Public
// License, v. 2.0. If a copy of the MPL was not distributed with this
// file, You can obtain one at http://mozilla.org/MPL/2.0/.

package whatsmeow

import (
	"context"
	"sync"
	"testing"
	"time"

	waBinary "go.mau.fi/whatsmeow/binary"
	"go.mau.fi/whatsmeow/store"
	"go.mau.fi/whatsmeow/types"
	"go.mau.fi/whatsmeow/types/events"
	waLog "go.mau.fi/whatsmeow/util/log"
)

type ackLog struct {
	mu   sync.Mutex
	acks []string
}

func (a *ackLog) ids() []string {
	a.mu.Lock()
	defer a.mu.Unlock()
	return append([]string(nil), a.acks...)
}

// ackClient acks synchronously and fails whichever events fail says.
func ackClient(t *testing.T, fail func(evt any) bool) (*Client, *ackLog) {
	t.Helper()
	own := guardOwnPN
	dev := &store.Device{ID: &own, LID: guardOwnLID}
	dev.SetAllStores(&store.NoopStore{})
	cli := NewClient(dev, waLog.Noop)
	cli.SynchronousAck = true
	cli.socket = offlineSocket(t)
	log := &ackLog{}
	cli.SentNodeHandler = func(_ context.Context, sent SentNode) {
		if sent.Node.Tag == "ack" {
			log.mu.Lock()
			log.acks = append(log.acks, sent.Node.AttrGetter().String("id"))
			log.mu.Unlock()
		}
	}
	cli.AddEventHandlerWithSuccessStatus(func(evt any) bool { return !fail(evt) })
	return cli, log
}

func pictureNotification(id string) *waBinary.Node {
	return &waBinary.Node{Tag: "notification", Attrs: waBinary.Attrs{"id": id, "type": "picture", "t": "1700000000", "from": pinTarget},
		Content: []waBinary.Node{{Tag: "set", Attrs: waBinary.Attrs{"jid": pinTarget, "id": "42"}}}}
}

func TestAFailedHandlerWithholdsTheNotificationAck(t *testing.T) {
	failing := true
	cli, log := ackClient(t, func(evt any) bool { _, ok := evt.(*events.Picture); return ok && failing })
	cli.handleNotification(t.Context(), pictureNotification("N1"))
	failing = false
	cli.handleNotification(t.Context(), pictureNotification("N2"))
	if got := log.ids(); len(got) != 1 || got[0] != "N2" {
		t.Fatalf("acks %v, want only N2", got)
	}
}

func TestAccountSyncAcksOnceItsHandlersTookIt(t *testing.T) {
	var mu sync.Mutex
	failing := true
	cli, log := ackClient(t, func(evt any) bool {
		mu.Lock()
		defer mu.Unlock()
		_, ok := evt.(*events.Blocklist)
		return ok && failing
	})
	node := func(id string) *waBinary.Node {
		return &waBinary.Node{Tag: "notification", Attrs: waBinary.Attrs{"id": id, "type": "account_sync", "t": "1700000000", "from": pinTarget},
			Content: []waBinary.Node{{Tag: "blocklist", Attrs: waBinary.Attrs{"dhash": "x"}}}}
	}
	cli.handleNotification(t.Context(), node("A1"))
	time.Sleep(100 * time.Millisecond)
	mu.Lock()
	failing = false
	mu.Unlock()
	cli.handleNotification(t.Context(), node("A2"))
	deadline := time.Now().Add(2 * time.Second)
	for len(log.ids()) == 0 && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if got := log.ids(); len(got) != 1 || got[0] != "A2" {
		t.Fatalf("acks %v, want only A2", got)
	}
}

func TestAGroupedReceiptIsNotAckedWhenAnyParticipantFailed(t *testing.T) {
	cli, log := ackClient(t, func(evt any) bool {
		r, ok := evt.(*events.Receipt)
		return ok && r.Sender == groupedFirst
	})
	node := groupedReceiptFixture()
	cli.handleReceipt(t.Context(), node)
	if got := log.ids(); len(got) != 0 {
		t.Fatalf("acked %v although the first participant's handler failed", got)
	}
}

var groupedFirst = types.NewJID("15550002222", types.DefaultUserServer)

func groupedReceiptFixture() *waBinary.Node {
	return &waBinary.Node{Tag: "receipt", Attrs: waBinary.Attrs{"id": "R1", "from": types.NewJID("120363000000000001", types.GroupServer), "type": "read", "t": "1700000000"},
		Content: []waBinary.Node{
			{Tag: "participants", Attrs: waBinary.Attrs{"key": "MSG1"}, Content: []waBinary.Node{
				{Tag: "user", Attrs: waBinary.Attrs{"jid": groupedFirst, "t": "1700000000"}},
			}},
			{Tag: "participants", Attrs: waBinary.Attrs{"key": "MSG2"}, Content: []waBinary.Node{
				{Tag: "user", Attrs: waBinary.Attrs{"jid": types.NewJID("15550003333", types.DefaultUserServer), "t": "1700000000"}},
			}},
		}}
}
