package vaxis

import (
	"image"
	"image/color"
	"testing"
)

// kitty's f=32 is straight alpha, and every scaler here works in
// premultiplied image.RGBA. Getting this backwards darkens every
// semi-transparent pixel of an icon instead of failing loudly.
func TestStraightRGBAUnpremultiplies(t *testing.T) {
	src := image.NewRGBA(image.Rect(0, 0, 2, 1))
	// half-transparent pure red, premultiplied
	src.SetRGBA(0, 0, color.RGBA{R: 0x80, G: 0, B: 0, A: 0x80})
	src.SetRGBA(1, 0, color.RGBA{R: 0xff, G: 0xff, B: 0xff, A: 0xff})

	got := straightRGBA(src)
	want := []byte{0xff, 0, 0, 0x80, 0xff, 0xff, 0xff, 0xff}
	if len(got) != len(want) {
		t.Fatalf("got %d bytes, want %d", len(got), len(want))
	}
	for i := range want {
		// the divide is integer, so allow the rounding kitty would not see
		if int(got[i])-int(want[i]) > 1 || int(want[i])-int(got[i]) > 1 {
			t.Fatalf("byte %d = %#x, want %#x (got %#v)", i, got[i], want[i], got)
		}
	}
}

// An NRGBA that is already tightly packed is handed straight through: no
// copy, no conversion.
func TestStraightRGBAPassesNRGBAThrough(t *testing.T) {
	src := image.NewNRGBA(image.Rect(0, 0, 3, 2))
	src.Pix[0] = 0x11
	got := straightRGBA(src)
	if &got[0] != &src.Pix[0] {
		t.Fatal("packed NRGBA was copied instead of shared")
	}
}
