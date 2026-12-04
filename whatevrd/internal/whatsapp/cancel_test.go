package whatsapp

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"whatevrd/internal/ingest"
)

func cancelClient(t *testing.T) *Client {
	t.Helper()
	c := onceClient(t)
	c.ctx = context.Background()
	c.o.Paths.MediaCacheDir = t.TempDir()
	return c
}

func TestACancelledSendLeavesTheQueueAndItsFile(t *testing.T) {
	c := cancelClient(t)
	ctx := context.Background()
	const chat = "917770000001@s.whatsapp.net"
	dir := filepath.Join(c.o.Paths.MediaCacheDir, "sent")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(dir, "send-1.mp4")
	if err := os.WriteFile(file, []byte("video"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := c.ingest.Queued(ctx, chat, "Q1", nil, file, Once{}); err != nil {
		t.Fatal(err)
	}
	if err := c.CancelSend(ctx, Ref{Chat: chat, ID: "Q1"}); err != nil {
		t.Fatal(err)
	}
	if err := c.ingest.MaySend(ctx, chat, "Q1"); !errors.Is(err, ingest.ErrCancelled) {
		t.Fatalf("may send after the cancel: %v", err)
	}
	if _, err := os.Stat(file); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("the sent copy stays: %v", err)
	}
	unsent, err := c.r.Unsent(ctx, nil, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(unsent) != 0 {
		t.Fatalf("still queued: %v", unsent)
	}
	// a second cancel is no error
	if err := c.CancelSend(ctx, Ref{Chat: chat, ID: "Q1"}); err != nil {
		t.Fatal(err)
	}
}

func TestCancellingANeverQueuedSendIsNotFound(t *testing.T) {
	c := cancelClient(t)
	err := c.CancelSend(context.Background(), Ref{Chat: "917770000001@s.whatsapp.net", ID: "NOPE"})
	if !errors.Is(err, ErrNotFound) {
		t.Fatalf("got %v", err)
	}
}

func TestACancelStopsTheUploadUnderWay(t *testing.T) {
	c := cancelClient(t)
	ref := Ref{Chat: "917770000001@s.whatsapp.net", ID: "Q2"}
	ctx, done := c.inFlight.start(context.Background(), ref)
	defer done()
	c.inFlight.stop(ref)
	select {
	case <-ctx.Done():
	case <-time.After(time.Second):
		t.Fatal("the upload goes on")
	}
	// stopping one not in flight does nothing
	c.inFlight.stop(Ref{Chat: ref.Chat, ID: "other"})
}
