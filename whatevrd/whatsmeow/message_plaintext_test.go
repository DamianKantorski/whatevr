// This Source Code Form is subject to the terms of the Mozilla Public
// License, v. 2.0. If a copy of the MPL was not distributed with this
// file, You can obtain one at http://mozilla.org/MPL/2.0/.

package whatsmeow

import (
	"bytes"
	"context"
	"testing"

	"google.golang.org/protobuf/encoding/protowire"
	"google.golang.org/protobuf/proto"

	"go.mau.fi/whatsmeow/proto/waE2E"
	"go.mau.fi/whatsmeow/types/events"
)

func TestMessageEventCarriesTheExactPlaintext(t *testing.T) {
	raw, err := proto.Marshal(&waE2E.Message{Conversation: proto.String("hi")})
	if err != nil {
		t.Fatal(err)
	}
	// a field this proto does not know, which a re-marshal would not keep in place
	raw = protowire.AppendTag(raw, 9999, protowire.BytesType)
	raw = protowire.AppendBytes(raw, []byte("future"))
	cli, info, node := decryptFixture(t, padded(raw), encNode(t))
	var got []*events.Message
	cli.AddEventHandler(func(evt any) {
		if msg, ok := evt.(*events.Message); ok {
			got = append(got, msg)
		}
	})
	cli.decryptMessages(context.Background(), info, node)
	if len(got) != 1 {
		t.Fatalf("expected one message event, got %d", len(got))
	}
	if !bytes.Equal(got[0].Plaintext, raw) || got[0].Message.GetConversation() != "hi" {
		t.Fatalf("plaintext %x, want %x", got[0].Plaintext, raw)
	}
}
