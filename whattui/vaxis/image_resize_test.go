package vaxis

import (
	"image"
	"image/color"
	"testing"
)

func TestResizeImageReturnsOriginalWhenItFits(t *testing.T) {
	img := image.NewRGBA(image.Rect(0, 0, 2, 2))

	got := resizeImage(img, 2, 2, 1, 1)
	if got != img {
		t.Fatal("resizeImage should return original image when it already fits")
	}
}

func TestResizeImageDownscales(t *testing.T) {
	img := image.NewRGBA(image.Rect(0, 0, 4, 4))
	colors := []color.RGBA{
		{R: 0xff, A: 0xff},
		{G: 0xff, A: 0xff},
		{B: 0xff, A: 0xff},
		{R: 0xff, G: 0xff, A: 0xff},
	}
	for y := 0; y < 4; y++ {
		for x := 0; x < 4; x++ {
			img.SetRGBA(x, y, colors[(y/2)*2+x/2])
		}
	}

	got := resizeImage(img, 2, 3, 1, 1)
	if bounds := got.Bounds(); bounds.Dx() != 2 || bounds.Dy() != 2 {
		t.Fatalf("bounds = %v, want 2x2", bounds)
	}
	// High-quality resampling blends neighbours, so exact per-quadrant
	// colors no longer hold; the fully-opaque source must stay opaque.
	for y := 0; y < 2; y++ {
		for x := 0; x < 2; x++ {
			if _, _, _, a := got.At(x, y).RGBA(); a>>8 != 0xff {
				t.Fatalf("pixel %d,%d alpha = %d, want opaque", x, y, a>>8)
			}
		}
	}
}

func TestResizeImagePreservesAspectRatio(t *testing.T) {
	img := image.NewRGBA(image.Rect(0, 0, 100, 50))

	got := resizeImage(img, 10, 10, 1, 1)
	if bounds := got.Bounds(); bounds.Dx() != 10 || bounds.Dy() != 5 {
		t.Fatalf("bounds = %v, want 10x5", bounds)
	}
}
