//go:build unix

package vaxis

import (
	"os"
	"os/signal"
	"syscall"
	"testing"
	"time"
)

// A terminal that supports in-band resize reports has still only promised to
// send them; ghostty sends none when the font size changes under a window that
// stands still, and an application that stopped listening to the kernel is
// then laid out for a grid that no longer exists.
func TestSigwinchIsListenedForEvenWithInBandResize(t *testing.T) {
	vx := &Vaxis{chSigWinSz: make(chan os.Signal, 1), chSigKill: make(chan os.Signal, 1)}
	vx.caps.inBandResize = true
	vx.setupSignals()
	t.Cleanup(func() {
		signal.Stop(vx.chSigWinSz)
		signal.Stop(vx.chSigKill)
	})

	if err := syscall.Kill(syscall.Getpid(), syscall.SIGWINCH); err != nil {
		t.Fatalf("raise SIGWINCH: %v", err)
	}
	select {
	case <-vx.chSigWinSz:
	case <-time.After(2 * time.Second):
		t.Fatal("SIGWINCH was not delivered, so a font size change would go unnoticed")
	}
}
