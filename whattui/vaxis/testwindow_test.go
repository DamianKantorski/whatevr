package vaxis

import "testing"

func TestNewOffscreenWindowReportsItsDimensions(t *testing.T) {
	win := NewOffscreenWindow(17, 9)
	if got, want := win.Vx.Size(), (Resize{Cols: 17, Rows: 9}); got != want {
		t.Fatalf("Size() = %#v, want %#v", got, want)
	}
	if cols, rows := win.Vx.Snapshot().Dimensions(); cols != 17 || rows != 9 {
		t.Fatalf("snapshot dimensions = %dx%d, want 17x9", cols, rows)
	}
}

func TestSnapshotSurvivesFrameMutationAndResize(t *testing.T) {
	win := NewOffscreenWindow(3, 2)
	want := Cell{Character: Character{Grapheme: "a", Width: 1}, Style: Style{Hyperlink: "https://example.com"}}
	win.SetCell(1, 1, want)
	win.ShowCursor(2, 1, CursorBeam)
	before := win.Vx.Snapshot()

	win.SetCell(1, 1, Cell{Character: Character{Grapheme: "b", Width: 1}})
	win.Vx.HideCursor()
	win.Vx.Resize(Resize{Cols: 5, Rows: 4})

	if cols, rows := before.Dimensions(); cols != 3 || rows != 2 {
		t.Fatalf("old snapshot dimensions = %dx%d, want 3x2", cols, rows)
	}
	if got, ok := before.Cell(1, 1); !ok || got != want {
		t.Fatalf("old snapshot cell = %#v, %t; want %#v, true", got, ok, want)
	}
	if _, ok := before.Cell(3, 0); ok {
		t.Fatal("out-of-bounds cell reported present")
	}
	if got := before.Cursor(); got != (CursorSnapshot{Column: 2, Row: 1, Style: CursorBeam, Visible: true}) {
		t.Fatalf("old snapshot cursor = %#v", got)
	}
	if cols, rows := win.Vx.Snapshot().Dimensions(); cols != 5 || rows != 4 {
		t.Fatalf("resized snapshot dimensions = %dx%d, want 5x4", cols, rows)
	}
}

func TestSnapshotPlacementsAreInspectableOrderedAndImmutable(t *testing.T) {
	win := NewOffscreenWindow(10, 6)
	win.Vx.place(placementKey{col: 4, row: 2, id: 12, w: 3, h: 2, xOff: 7, yOff: 8, z: -3}, nil)
	win.Vx.place(placementKey{col: 1, row: 5, id: 9, w: 2, h: 1, xOff: 3, yOff: 4, z: 6}, nil)

	snapshot := win.Vx.Snapshot()
	got := snapshot.Placements()
	want := []PlacementSnapshot{
		{Column: 1, Row: 5, Width: 2, Height: 1, ImageID: 9, XOffset: 3, YOffset: 4, ZIndex: 6},
		{Column: 4, Row: 2, Width: 3, Height: 2, ImageID: 12, XOffset: 7, YOffset: 8, ZIndex: -3},
	}
	if len(got) != len(want) {
		t.Fatalf("placements = %#v, want %#v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("placement %d = %#v, want %#v", i, got[i], want[i])
		}
	}

	got[0].Column = 99
	win.Vx.BeginGraphicsFrame()
	if again := snapshot.Placements(); again[0] != want[0] || len(again) != 2 {
		t.Fatalf("snapshot placements changed through returned slice or source frame: %#v", again)
	}
}
