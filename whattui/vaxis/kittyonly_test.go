package vaxis

import (
	"bytes"
	"io"
	"reflect"
	"testing"
)

func discardVaxis() *Vaxis {
	vx := &Vaxis{}
	vx.tw = &writer{
		buf:      bytes.NewBuffer(nil),
		terminal: &terminalWriter{w: io.Discard},
		vx:       vx,
	}
	return vx
}

// Anything assumeKitty forgets is a capability the terminal has and we do not
// use, silently. Enumerating the struct means a new field upstream fails here
// rather than quietly degrading kitty-only mode.
func TestAssumeKittySetsEveryCapability(t *testing.T) {
	vx := discardVaxis()
	vx.assumeKitty(Options{EnableSGRPixels: true})

	// sixels is deliberately off: kitty graphics is strictly better and
	// enabling it only turns on sixel scrolling.
	unset := map[string]bool{"sixels": true}

	caps := reflect.ValueOf(vx.caps)
	for i := 0; i < caps.NumField(); i += 1 {
		name := caps.Type().Field(i).Name
		if got := caps.Field(i).Bool(); got == unset[name] {
			t.Errorf("caps.%s = %v, want %v", name, got, !unset[name])
		}
	}
	if vx.graphicsProtocol != kitty {
		t.Errorf("graphicsProtocol = %d, want kitty", vx.graphicsProtocol)
	}
}

func TestAssumeKittyHonoursOptions(t *testing.T) {
	vx := discardVaxis()
	vx.assumeKitty(Options{
		DisableKittyKeyboard:     true,
		DisableVisibilityReports: true,
	})
	if vx.caps.kittyKeyboard {
		t.Error("kitty keyboard enabled despite DisableKittyKeyboard")
	}
	if vx.caps.visibilityReports {
		t.Error("visibility reports enabled despite DisableVisibilityReports")
	}
	if vx.caps.sgrPixels {
		t.Error("sgr pixels enabled without EnableSGRPixels")
	}
}
