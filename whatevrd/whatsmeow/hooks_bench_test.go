// This Source Code Form is subject to the terms of the Mozilla Public
// License, v. 2.0. If a copy of the MPL was not distributed with this
// file, You can obtain one at http://mozilla.org/MPL/2.0/.

package whatsmeow

import (
	"context"
	"testing"

	waBinary "go.mau.fi/whatsmeow/binary"
	"go.mau.fi/whatsmeow/store"
	waLog "go.mau.fi/whatsmeow/util/log"
)

// the allocation counts of these two have to match: RawNode goes by value so
// a set hook costs nothing extra per stanza. both let the node through so the
// only difference is the hook.
//
//	go test -run XXX -bench BenchmarkRawNodeHook -benchmem

func benchmarkHandleFrame(b *testing.B, cli *Client) {
	queue := make(chan *waBinary.Node, handlerQueueSize)
	done := make(chan struct{})
	defer close(done)
	go func() {
		for {
			select {
			case <-queue:
			case <-done:
				return
			}
		}
	}()
	frame := marshaled(b, receiptNode)
	b.ReportAllocs()
	for b.Loop() {
		cli.handleFrame(context.Background(), frame, queue)
	}
}

func BenchmarkRawNodeHookUnset(b *testing.B) {
	benchmarkHandleFrame(b, NewClient(&store.Device{}, waLog.Noop))
}

func BenchmarkRawNodeHookSet(b *testing.B) {
	cli := NewClient(&store.Device{}, waLog.Noop)
	cli.RawNodeHandler = func(_ context.Context, raw RawNode) (*waBinary.Node, bool) {
		if len(raw.Frame) == 0 {
			b.Fatal("no frame")
		}
		return nil, false
	}
	benchmarkHandleFrame(b, cli)
}
