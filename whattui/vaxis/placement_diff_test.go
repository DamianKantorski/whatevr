package vaxis

import (
	"bytes"
	"io"
	"strings"
	"testing"
)

// fakePlacer records what the diff asked it to do.
type fakePlacer struct{ tag string }

func (f *fakePlacer) writePlacement(w io.Writer, _ placementKey) {
	_, _ = io.WriteString(w, "<place "+f.tag+">")
}

func (f *fakePlacer) deletePlacement(w io.Writer, _ placementKey) {
	_, _ = io.WriteString(w, "<delete "+f.tag+">")
}

// A placement staged after a render that had none has to go out. It did not,
// because the last frame and the next frame were the same map.
func TestAPlacementStagedAfterTheFirstRenderStillGoesOut(t *testing.T) {
	var out bytes.Buffer
	vx := newWriterTestVaxis(&out)

	vx.render()
	if _, err := vx.tw.Flush(); err != nil {
		t.Fatal(err)
	}
	out.Reset()

	vx.place(placementKey{col: 1, row: 0, id: 7, w: 1, h: 1}, &fakePlacer{tag: "a"})
	vx.render()
	if _, err := vx.tw.Flush(); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "<place a>") {
		t.Fatalf("second frame did not place: %q", out.String())
	}
}

func TestAPlacementNobodyStagedAgainIsDeleted(t *testing.T) {
	var out bytes.Buffer
	vx := newWriterTestVaxis(&out)

	vx.place(placementKey{col: 1, row: 0, id: 7, w: 1, h: 1}, &fakePlacer{tag: "a"})
	vx.render()
	if _, err := vx.tw.Flush(); err != nil {
		t.Fatal(err)
	}
	out.Reset()

	vx.render()
	if _, err := vx.tw.Flush(); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "<delete a>") {
		t.Fatalf("frame with nothing staged did not delete: %q", out.String())
	}
}

func TestAnUnchangedPlacementIsNotWrittenTwice(t *testing.T) {
	var out bytes.Buffer
	vx := newWriterTestVaxis(&out)
	key := placementKey{col: 1, row: 0, id: 7, w: 1, h: 1}

	vx.place(key, &fakePlacer{tag: "a"})
	vx.render()
	if _, err := vx.tw.Flush(); err != nil {
		t.Fatal(err)
	}
	out.Reset()

	vx.place(key, &fakePlacer{tag: "a"})
	vx.render()
	if _, err := vx.tw.Flush(); err != nil {
		t.Fatal(err)
	}
	if got := out.String(); strings.Contains(got, "<place a>") || strings.Contains(got, "<delete a>") {
		t.Fatalf("unchanged placement was rewritten: %q", got)
	}
}

func TestBeginGraphicsFrameDropsPlacementsFromSuppressedFrame(t *testing.T) {
	var out bytes.Buffer
	vx := newWriterTestVaxis(&out)
	vx.visibility = visibilityState{known: true, potentiallyVisible: false}

	vx.BeginGraphicsFrame()
	vx.place(placementKey{col: 0, row: 0, id: 7, w: 1, h: 1}, &fakePlacer{tag: "old"})
	vx.Render()

	vx.BeginGraphicsFrame()
	vx.place(placementKey{col: 1, row: 0, id: 8, w: 1, h: 1}, &fakePlacer{tag: "current"})
	vx.Render()

	vx.setVisibility(true)
	vx.Render()
	if _, err := vx.tw.Flush(); err != nil {
		t.Fatal(err)
	}
	if got := out.String(); strings.Contains(got, "<place old>") || !strings.Contains(got, "<place current>") {
		t.Fatalf("visible frame placed stale graphics: %q", got)
	}
}
