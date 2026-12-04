// Copyright (c) 2026 Harsh Sharma
//
// This Source Code Form is subject to the terms of the Mozilla Public
// License, v. 2.0. If a copy of the MPL was not distributed with this
// file, You can obtain one at http://mozilla.org/MPL/2.0/.

package whatsmeow

import (
	"bytes"
	"compress/zlib"
	"errors"
	"strings"
	"testing"

	"google.golang.org/protobuf/proto"

	"go.mau.fi/whatsmeow/proto/waCommon"
	"go.mau.fi/whatsmeow/proto/waHistorySync"
	"go.mau.fi/whatsmeow/proto/waWeb"
)

func historyMsg(id string, secret []byte, text string) *waHistorySync.HistorySyncMsg {
	return &waHistorySync.HistorySyncMsg{Message: &waWeb.WebMessageInfo{
		Key:           &waCommon.MessageKey{ID: proto.String(id), FromMe: proto.Bool(true)},
		Participant:   proto.String("1@s.whatsapp.net"),
		MessageSecret: secret,
		PushName:      proto.String(text),
	}}
}

func historyBlob(t *testing.T, hs *waHistorySync.HistorySync) []byte {
	t.Helper()
	raw, err := proto.Marshal(hs)
	if err != nil {
		t.Fatal(err)
	}
	var buf bytes.Buffer
	zw := zlib.NewWriter(&buf)
	zw.Write(raw)
	zw.Close()
	return buf.Bytes()
}

func TestAHistoryBlobStreamsAsItParses(t *testing.T) {
	convs := []*waHistorySync.Conversation{
		{ID: proto.String("a@s.whatsapp.net"), Name: proto.String("a"), Messages: []*waHistorySync.HistorySyncMsg{
			historyMsg("A1", []byte("s1"), "x"), historyMsg("A2", nil, "y"),
		}},
		{ID: proto.String("b@s.whatsapp.net"), TcToken: []byte("tok"), UnreadCount: proto.Uint32(3)},
		{ID: proto.String("c@g.us"), Messages: []*waHistorySync.HistorySyncMsg{historyMsg("C1", nil, "z")}},
	}
	hs := &waHistorySync.HistorySync{
		SyncType:      waHistorySync.HistorySync_RECENT.Enum(),
		Conversations: convs,
		ChunkOrder:    proto.Uint32(4),
		Progress:      proto.Uint32(50),
		Pushnames:     []*waHistorySync.Pushname{{ID: proto.String("a@s.whatsapp.net"), Pushname: proto.String("A")}},
		PhoneNumberToLidMappings: []*waHistorySync.PhoneNumberToLIDMapping{
			{PnJID: proto.String("1@s.whatsapp.net"), LidJID: proto.String("2@lid")},
		},
		NctSalt: []byte("salt"),
	}
	var got []*waHistorySync.Conversation
	rest, secrets, err := readHistoryStream(historyBlob(t, hs), func(c *waHistorySync.Conversation) error {
		got = append(got, c)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != len(convs) {
		t.Fatalf("%d conversations, want %d", len(got), len(convs))
	}
	for i := range convs {
		if !proto.Equal(got[i], convs[i]) {
			t.Fatalf("conversation %d is %v, want %v", i, got[i], convs[i])
		}
	}
	want := proto.Clone(hs).(*waHistorySync.HistorySync)
	want.Conversations = nil
	if !proto.Equal(rest, want) {
		t.Fatalf("rest is %v, want %v", rest, want)
	}
	// a's secret message and b's token; c has neither
	if len(secrets) != 2 || secrets[0].GetID() != "a@s.whatsapp.net" || len(secrets[0].Messages) != 1 ||
		secrets[0].Messages[0].GetMessage().GetPushName() != "" || string(secrets[0].Messages[0].GetMessage().GetMessageSecret()) != "s1" ||
		secrets[1].GetID() != "b@s.whatsapp.net" || string(secrets[1].GetTcToken()) != "tok" {
		t.Fatalf("secrets %v", secrets)
	}
}

func TestAHistoryBlobStopsWhenTold(t *testing.T) {
	hs := &waHistorySync.HistorySync{SyncType: waHistorySync.HistorySync_RECENT.Enum(), Conversations: []*waHistorySync.Conversation{
		{ID: proto.String("a@s.whatsapp.net")}, {ID: proto.String("b@s.whatsapp.net")},
	}}
	stop := errors.New("stop")
	n := 0
	if _, _, err := readHistoryStream(historyBlob(t, hs), func(*waHistorySync.Conversation) error {
		n++
		return stop
	}); !errors.Is(err, stop) || n != 1 {
		t.Fatalf("err %v after %d", err, n)
	}
}

func TestABrokenHistoryBlobSaysHow(t *testing.T) {
	none := func(*waHistorySync.Conversation) error { return nil }
	if _, _, err := readHistoryStream([]byte("junk"), none); err == nil || !strings.HasPrefix(err.Error(), "failed to prepare to decompress") {
		t.Fatalf("junk: %v", err)
	}
	blob := historyBlob(t, &waHistorySync.HistorySync{SyncType: waHistorySync.HistorySync_RECENT.Enum(), Conversations: []*waHistorySync.Conversation{{ID: proto.String("a@s.whatsapp.net")}}})
	if _, _, err := readHistoryStream(blob[:len(blob)-6], none); err == nil || !strings.HasPrefix(err.Error(), "failed to decompress") {
		t.Fatalf("cut short: %v", err)
	}
	var buf bytes.Buffer
	zw := zlib.NewWriter(&buf)
	zw.Write([]byte{0x12, 0x02, 0xff, 0xff})
	zw.Close()
	if _, _, err := readHistoryStream(buf.Bytes(), none); err == nil || !strings.HasPrefix(err.Error(), "failed to unmarshal") {
		t.Fatalf("bad conversation: %v", err)
	}
}
