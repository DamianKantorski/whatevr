// Copyright (c) 2026 Harsh Sharma
//
// This Source Code Form is subject to the terms of the Mozilla Public
// License, v. 2.0. If a copy of the MPL was not distributed with this
// file, You can obtain one at http://mozilla.org/MPL/2.0/.

package whatsmeow

import (
	"bufio"
	"bytes"
	"compress/zlib"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"math"

	"google.golang.org/protobuf/encoding/protowire"
	"google.golang.org/protobuf/proto"

	"go.mau.fi/whatsmeow/proto/waE2E"
	"go.mau.fi/whatsmeow/proto/waHistorySync"
	"go.mau.fi/whatsmeow/proto/waWeb"
)

// historyConversationsField is HistorySync.conversations
const historyConversationsField = 2

// DownloadHistorySyncStream is DownloadHistorySync for a blob too big to hold
// decompressed and parsed at once. It decompresses as it reads and hands each
// conversation to conv before reading the next, so only the compressed blob
// and one conversation are held. The returned HistorySync has everything in
// the blob except the conversations. Storage always runs before it returns,
// in the same order as DownloadHistorySync's.
func (cli *Client) DownloadHistorySyncStream(ctx context.Context, notif *waE2E.HistorySyncNotification, conv func(*waHistorySync.Conversation) error) (*waHistorySync.HistorySync, error) {
	var data []byte
	var err error
	if notif.InitialHistBootstrapInlinePayload != nil {
		data = notif.InitialHistBootstrapInlinePayload
	} else if data, err = cli.Download(ctx, notif); err != nil {
		return nil, fmt.Errorf("failed to download: %w", err)
	}
	historySync, secrets, err := readHistoryStream(data, conv)
	if err != nil {
		return nil, err
	}
	cli.Log.Debugf("Received history sync (type %s, chunk %d, progress %d)", historySync.GetSyncType(), historySync.GetChunkOrder(), historySync.GetProgress())
	if err := cli.storeNCTSalt(ctx, historySync.GetNctSalt()); err != nil {
		cli.Log.Warnf("Failed to store NCT salt from history sync: %v", err)
	}
	if len(historySync.GetPhoneNumberToLidMappings()) > 0 {
		cli.storeHistoricalPNLIDMappings(ctx, historySync.GetPhoneNumberToLidMappings())
	}
	if historySync.GetSyncType() == waHistorySync.HistorySync_PUSH_NAME {
		cli.handleHistoricalPushNames(ctx, historySync.GetPushnames())
	} else if len(secrets) > 0 {
		cli.storeHistoricalMessageSecrets(ctx, secrets)
	}
	if historySync.GlobalSettings != nil {
		cli.storeGlobalSettings(ctx, historySync.GlobalSettings)
	}
	if historySync.CompanionMetaNonce != nil {
		cli.storeCompanionMetaNonce(ctx, historySync.GetCompanionMetaNonce())
	}
	return historySync, nil
}

// readHistoryStream decompresses and parses a history blob, handing each
// conversation to conv as it is read. secrets is the conversations cut down
// to what storeHistoricalMessageSecrets reads.
func readHistoryStream(data []byte, conv func(*waHistorySync.Conversation) error) (*waHistorySync.HistorySync, []*waHistorySync.Conversation, error) {
	reader, err := zlib.NewReader(bytes.NewReader(data))
	if err != nil {
		return nil, nil, fmt.Errorf("failed to prepare to decompress: %w", err)
	}
	r := bufio.NewReader(reader)
	var rest, buf []byte
	// secrets need the blob's lid mappings, which come after the
	// conversations, so what they need is kept until the end
	var secrets []*waHistorySync.Conversation
	for {
		tag, err := binary.ReadUvarint(r)
		if errors.Is(err, io.EOF) {
			break
		} else if err != nil {
			return nil, nil, fmt.Errorf("failed to decompress: %w", err)
		}
		num, typ := protowire.Number(tag>>3), protowire.Type(tag&7)
		if num <= 0 {
			return nil, nil, fmt.Errorf("failed to unmarshal: field number %d", num)
		}
		switch typ {
		case protowire.VarintType:
			v, err := binary.ReadUvarint(r)
			if err != nil {
				return nil, nil, fmt.Errorf("failed to decompress: %w", err)
			}
			rest = protowire.AppendVarint(protowire.AppendTag(rest, num, typ), v)
		case protowire.Fixed32Type, protowire.Fixed64Type:
			n := 4
			if typ == protowire.Fixed64Type {
				n = 8
			}
			buf = growHistoryBuf(buf, n)
			if _, err := io.ReadFull(r, buf); err != nil {
				return nil, nil, fmt.Errorf("failed to decompress: %w", err)
			}
			rest = append(protowire.AppendTag(rest, num, typ), buf...)
		case protowire.BytesType:
			n, err := binary.ReadUvarint(r)
			if err != nil {
				return nil, nil, fmt.Errorf("failed to decompress: %w", err)
			}
			// protobuf's own limit
			if n > math.MaxInt32 {
				return nil, nil, fmt.Errorf("failed to unmarshal: field %d is %d bytes", num, n)
			}
			buf = growHistoryBuf(buf, int(n))
			if _, err := io.ReadFull(r, buf); err != nil {
				return nil, nil, fmt.Errorf("failed to decompress: %w", err)
			}
			if num != historyConversationsField {
				rest = protowire.AppendBytes(protowire.AppendTag(rest, num, typ), buf)
				continue
			}
			var c waHistorySync.Conversation
			if err := proto.Unmarshal(buf, &c); err != nil {
				return nil, nil, fmt.Errorf("failed to unmarshal: %w", err)
			}
			if s := secretsOf(&c); s != nil {
				secrets = append(secrets, s)
			}
			if err := conv(&c); err != nil {
				return nil, nil, err
			}
		default:
			return nil, nil, fmt.Errorf("failed to unmarshal: wire type %d", typ)
		}
	}
	var historySync waHistorySync.HistorySync
	if err := proto.Unmarshal(rest, &historySync); err != nil {
		return nil, nil, fmt.Errorf("failed to unmarshal: %w", err)
	}
	return &historySync, secrets, nil
}

func growHistoryBuf(b []byte, n int) []byte {
	if cap(b) < n {
		return make([]byte, n)
	}
	return b[:n]
}

// secretsOf is c cut down to what storeHistoricalMessageSecrets reads, nil
// when that is nothing.
func secretsOf(c *waHistorySync.Conversation) *waHistorySync.Conversation {
	out := &waHistorySync.Conversation{
		ID:                     c.ID,
		TcToken:                c.TcToken,
		TcTokenTimestamp:       c.TcTokenTimestamp,
		TcTokenSenderTimestamp: c.TcTokenSenderTimestamp,
	}
	for _, msg := range c.GetMessages() {
		m := msg.GetMessage()
		if m.GetMessageSecret() == nil {
			continue
		}
		out.Messages = append(out.Messages, &waHistorySync.HistorySyncMsg{Message: &waWeb.WebMessageInfo{
			Key: m.GetKey(), Participant: m.Participant, MessageSecret: m.GetMessageSecret(),
		}})
	}
	if out.TcToken == nil && len(out.Messages) == 0 {
		return nil
	}
	return out
}
