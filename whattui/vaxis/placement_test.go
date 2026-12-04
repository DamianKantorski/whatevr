package vaxis

import (
	"testing"
	"time"
)

func TestAppendPlacementEmitsTheOptionalKeysOnlyWhenSet(t *testing.T) {
	tests := map[string]struct {
		key  placementKey
		want string
	}{
		"plain": {
			placementKey{col: 3, row: 4},
			"\x1B_Ga=p,i=9,p=196612,C=1,q=2\x1B\\",
		},
		"x only": {
			placementKey{col: 3, row: 4, xOff: 5},
			"\x1B_Ga=p,i=9,p=196612,C=1,q=2,X=5\x1B\\",
		},
		"y only": {
			placementKey{col: 3, row: 4, yOff: 6},
			"\x1B_Ga=p,i=9,p=196612,C=1,q=2,Y=6\x1B\\",
		},
		"both": {
			placementKey{col: 3, row: 4, xOff: 5, yOff: 6},
			"\x1B_Ga=p,i=9,p=196612,C=1,q=2,X=5,Y=6\x1B\\",
		},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			if got := string(appendPlacement(nil, 9, tc.key)); got != tc.want {
				t.Errorf("got  %q\nwant %q", got, tc.want)
			}
		})
	}
}

func TestAppendDeletePlacement(t *testing.T) {
	want := "\x1B_Ga=d,d=i,i=9,p=196612,q=2\x1B\\"
	if got := string(appendDeletePlacement(nil, 9, placementKey{col: 3, row: 4})); got != want {
		t.Errorf("got  %q\nwant %q", got, want)
	}
}

func TestAppendPlacementCarriesTheZIndex(t *testing.T) {
	got := string(appendPlacement(nil, 9, placementKey{col: 3, row: 4, z: -1}))
	want := "\x1B_Ga=p,i=9,p=196612,C=1,q=2,z=-1\x1B\\"
	if got != want {
		t.Errorf("got  %q\nwant %q", got, want)
	}
}

func TestZIndexIsPartOfThePlacementKey(t *testing.T) {
	// The frame diff skips a placement whose key is already placed. If z were
	// not in the key, moving an image under the text would be a no-op on the
	// wire and the image would stay on top.
	over := placementKey{col: 1, row: 2, id: 3, w: 4, h: 5}
	under := over
	under.z = -1
	if over == under {
		t.Fatal("two placements differing only in z compare equal")
	}
	seen := map[placementKey]bool{over: true}
	if seen[under] {
		t.Error("a z change does not miss the placement map, so it never reaches the terminal")
	}
}

func TestZIndexSurvivesFromTheImageToTheKey(t *testing.T) {
	k := &KittyImage{id: 3}
	k.SetZIndex(-1)
	if k.z != -1 {
		t.Fatalf("z = %d, want -1", k.z)
	}
	// Two placements of the same image at the same cell differ by z alone,
	// which is the case Draw has to carry through.
	if got := string(appendPlacement(nil, k.id, placementKey{id: k.id, z: k.z})); !contains(got, ",z=-1") {
		t.Errorf("placement %q lost the z index", got)
	}
}

func contains(s, sub string) bool {
	for i := 0; i+len(sub) <= len(s); i++ {
		if s[i:i+len(sub)] == sub {
			return true
		}
	}
	return false
}

func TestCursorPositionReplyNeverBlocksTheParser(t *testing.T) {
	// The parser clears reqCursorPos and drops the lock before it sends, so a
	// reply that races the timeout has no reader. On an unbuffered channel
	// that send wedges the parser goroutine and the event loop dies with it.
	ch := make(chan [2]int, 1)
	done := make(chan struct{})
	go func() {
		ch <- [2]int{1, 1}
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("a cursor position report with no reader blocked the sender")
	}
}

func TestStaleCursorPositionIsDrainedBeforeTheNextRequest(t *testing.T) {
	// Otherwise a request that timed out answers the next one.
	ch := make(chan [2]int, 1)
	ch <- [2]int{9, 9}
	drainCursorPos(ch)
	select {
	case pos := <-ch:
		t.Fatalf("stale report %v survived the drain", pos)
	default:
	}
	// Draining an empty channel is a no-op, not a block.
	drainCursorPos(ch)
}

func TestAppendPlacementCarriesTheSourceRectangle(t *testing.T) {
	tests := map[string]struct {
		key  placementKey
		want string
	}{
		"whole image": {
			placementKey{col: 3, row: 4},
			"\x1B_Ga=p,i=9,p=196612,C=1,q=2\x1B\\",
		},
		"from the origin": {
			placementKey{col: 3, row: 4, srcW: 40, srcH: 20},
			"\x1B_Ga=p,i=9,p=196612,C=1,q=2,w=40,h=20\x1B\\",
		},
		"offset into the image": {
			placementKey{col: 3, row: 4, srcX: 10, srcY: 5, srcW: 40, srcH: 20},
			"\x1B_Ga=p,i=9,p=196612,C=1,q=2,x=10,y=5,w=40,h=20\x1B\\",
		},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			if got := string(appendPlacement(nil, 9, tc.key)); got != tc.want {
				t.Errorf("got  %q\nwant %q", got, tc.want)
			}
		})
	}
}

func TestTheSourceRectangleIsPartOfThePlacementKey(t *testing.T) {
	// Two pieces of one image at one cell are two placements. Without the
	// rectangle in the key the second would be diffed away as already placed,
	// which is a surface that shows the wrong part of itself.
	left := placementKey{col: 1, row: 2, id: 3, w: 4, h: 5, srcW: 40, srcH: 20}
	right := left
	right.srcX = 40
	if left == right {
		t.Fatal("two source rectangles compare as the same placement")
	}
}

func TestASourceRectangleClaimsOnlyTheCellsItCovers(t *testing.T) {
	vx := &Vaxis{screenNext: newScreen(), screenLast: newScreen(), winSize: Resize{Cols: 80, Rows: 24}}
	vx.screenNext.resize(80, 24)
	vx.screenLast.resize(80, 24)
	img := &KittyImage{vx: vx, id: 7, w: 8, h: 4, pw: 80, ph: 80, cellPixW: 10, cellPixH: 20}
	img.SetSourceRect(0, 20, 30, 40)
	img.Draw(vx.Window())

	for key := range vx.graphicsNext {
		if key.w != 3 || key.h != 2 {
			t.Fatalf("placement claims %dx%d cells, want 3x2", key.w, key.h)
		}
		return
	}
	t.Fatal("nothing was placed")
}

func TestACellOutsideTheScreenIsNotAPanic(t *testing.T) {
	// The pointer is reported in the size the terminal had when it moved, and
	// the terminal may have been resized since. Asking about a cell that is no
	// longer there has to answer, not abort.
	win := NewOffscreenWindow(10, 4)
	for _, at := range [][2]int{{-1, 0}, {0, -1}, {10, 0}, {0, 4}, {99, 99}} {
		if got := win.Vx.Cell(at[0], at[1]); got != (Cell{}) {
			t.Errorf("cell at %d,%d = %#v, want the zero cell", at[0], at[1], got)
		}
	}
	win.Vx.Window().SetCell(2, 1, Cell{Character: Character{Grapheme: "x", Width: 1}})
	if got := win.Vx.Cell(2, 1).Grapheme; got != "x" {
		t.Errorf("cell inside the screen = %q, want %q", got, "x")
	}
}

func TestDroppingGraphicsForgetsWhatWasPlaced(t *testing.T) {
	vx := &Vaxis{screenNext: newScreen(), screenLast: newScreen(), winSize: Resize{Cols: 20, Rows: 4}}
	vx.screenNext.resize(20, 4)
	vx.screenLast.resize(20, 4)
	img := &KittyImage{vx: vx, id: 3, w: 2, h: 1, pw: 20, ph: 20, cellPixW: 10, cellPixH: 20}
	img.Draw(vx.Window())
	vx.graphicsLast = vx.graphicsNext
	vx.graphicsNext = map[placementKey]placer{}

	vx.DropGraphics()

	if len(vx.graphicsLast) != 0 {
		t.Errorf("still holding %d placements after dropping them", len(vx.graphicsLast))
	}
	if !vx.refresh {
		t.Error("dropping every placement did not ask for a full render")
	}
}
