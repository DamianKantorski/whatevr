package vaxis

import (
	"bytes"
	"strconv"
	"strings"
	"testing"
	"unicode/utf8"
)

// newMulticellTestVaxis is a Vaxis with a screen big enough for a block and
// the capabilities to draw one.
func newMulticellTestVaxis(out *bytes.Buffer, cols, rows int) *Vaxis {
	vx := &Vaxis{
		screenNext: newScreen(),
		screenLast: newScreen(),
		charCache:  make(map[string]int),
	}
	vx.screenNext.resize(cols, rows)
	vx.screenLast.resize(cols, rows)
	vx.tw = &writer{
		buf:      bytes.NewBuffer(make([]byte, 0, 1024)),
		terminal: &terminalWriter{w: out},
		vx:       vx,
	}
	vx.caps.explicitWidth = true
	vx.caps.textScale = true
	vx.winSize = Resize{Cols: cols, Rows: rows}
	return vx
}

func (vx *Vaxis) testWindow() Window {
	return Window{Vx: vx, Width: vx.screenNext.cols, Height: vx.screenNext.rows}
}

func TestSetMulticellStampsTheWholeBlock(t *testing.T) {
	vx := newMulticellTestVaxis(&bytes.Buffer{}, 10, 6)
	win := vx.testWindow()

	claimed := win.SetMulticell(1, 1, Cell{
		Character: Character{Grapheme: "A", Width: 1},
		Size:      Scaled(2, 1),
	})
	if claimed != 2 {
		t.Fatalf("claimed %d columns, want 2", claimed)
	}

	owner := vx.screenNext.cell(1, 1)
	if owner.Grapheme != "A" || owner.Size.Scale() != 2 {
		t.Fatalf("owner = %+v", owner)
	}
	// Three covered cells: right, below, and below-right.
	for _, at := range [][3]int{{2, 1, 1}, {1, 2, 0}, {2, 2, 1}} {
		c := vx.screenNext.cell(at[0], at[1])
		dx, dy, ok := c.Size.continuation()
		if !ok {
			t.Errorf("cell %d,%d is not a continuation: %+v", at[0], at[1], c)
			continue
		}
		if dx != at[2] || dy != at[1]-1 {
			t.Errorf("cell %d,%d points back %d,%d", at[0], at[1], dx, dy)
		}
	}
	if !vx.screenNext.multicell {
		t.Error("the screen was not marked as holding a multicell character")
	}
}

func TestSetCellClearsSizingSoThereIsOneWayIn(t *testing.T) {
	vx := newMulticellTestVaxis(&bytes.Buffer{}, 10, 6)
	win := vx.testWindow()
	win.SetCell(0, 0, Cell{
		Character: Character{Grapheme: "A", Width: 1},
		Size:      Scaled(3, 2),
	})
	if got := vx.screenNext.cell(0, 0).Size; got != 0 {
		t.Errorf("SetCell kept sizing %v", got)
	}
}

func TestSetMulticellRefusesABlockThatDoesNotFit(t *testing.T) {
	vx := newMulticellTestVaxis(&bytes.Buffer{}, 10, 6)
	win := vx.testWindow()

	tests := map[string]struct{ col, row, scale, width int }{
		// A block overhanging the right margin wraps, because vaxis leaves
		// autowrap on, and takes the rest of the frame with it.
		"off the right": {9, 0, 2, 1},
		// One overhanging the bottom is discarded by the terminal outright,
		// so it would simply vanish.
		"off the bottom": {0, 5, 2, 1},
		"far too big":    {0, 0, 7, 7},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			got := win.SetMulticell(tc.col, tc.row, Cell{
				Character: Character{Grapheme: "A", Width: 1},
				Size:      Scaled(tc.scale, tc.width),
			})
			if got != 0 {
				t.Errorf("claimed %d columns, want 0", got)
			}
		})
	}
}

func TestSetMulticellRefusesToLandOnASixel(t *testing.T) {
	vx := newMulticellTestVaxis(&bytes.Buffer{}, 10, 6)
	win := vx.testWindow()
	vx.screenNext.setCellDirect(1, 1, Cell{sixel: true})
	if got := win.SetMulticell(0, 0, Cell{
		Character: Character{Grapheme: "A", Width: 1},
		Size:      Scaled(2, 1),
	}); got != 0 {
		t.Errorf("claimed %d columns over a sixel, want 0", got)
	}
}

func TestAnOverlappingBlockTakesTheWholeOldCharacter(t *testing.T) {
	// Overwriting any cell of a multicell character erases the character, so
	// a stale owner left behind would still emit and eat cells the new one
	// needs.
	vx := newMulticellTestVaxis(&bytes.Buffer{}, 12, 6)
	win := vx.testWindow()

	win.SetMulticell(0, 0, Cell{Character: Character{Grapheme: "A", Width: 1}, Size: Scaled(3, 1)})
	win.SetMulticell(2, 2, Cell{Character: Character{Grapheme: "B", Width: 1}, Size: Scaled(2, 1)})

	if got := vx.screenNext.cell(0, 0); got.Grapheme == "A" {
		t.Error("the old owner survived a block landing on its footprint")
	}
	for _, at := range [][2]int{{1, 0}, {0, 1}, {1, 1}, {2, 0}, {0, 2}} {
		if c := vx.screenNext.cell(at[0], at[1]); c.Grapheme == "A" {
			t.Errorf("cell %d,%d still belongs to the old character", at[0], at[1])
		}
	}
	if got := vx.screenNext.cell(2, 2); got.Grapheme != "B" {
		t.Errorf("the new owner is not at 2,2: %+v", got)
	}
}

// TestUnchangedMulticellEmitsNothingOnTheSecondRender is the flicker bug,
// named.
//
// If the footprint bookkeeping is row-local, the cells below the owner compare
// unequal every frame and get written every frame. Every write to a covered
// cell erases the whole character, so a scale-2 glyph flickers itself out of
// existence at frame rate while burning a full repaint each time.
func TestUnchangedMulticellEmitsNothingOnTheSecondRender(t *testing.T) {
	var out bytes.Buffer
	vx := newMulticellTestVaxis(&out, 12, 6)
	win := vx.testWindow()

	stage := func() {
		win.SetMulticell(1, 1, Cell{
			Character: Character{Grapheme: "A", Width: 1},
			Size:      Scaled(2, 1),
		})
	}

	stage()
	vx.render()
	vx.tw.buf.Reset()

	stage()
	vx.render()
	if got := vx.tw.buf.String(); strings.Contains(got, "]66;s=") {
		t.Errorf("an unchanged scale-2 character was re-emitted: %q", got)
	}
}

func TestAMulticellCharacterIsEmittedOnceAtItsOwner(t *testing.T) {
	var out bytes.Buffer
	vx := newMulticellTestVaxis(&out, 12, 6)
	win := vx.testWindow()
	win.SetMulticell(1, 1, Cell{
		Character: Character{Grapheme: "A", Width: 1},
		Size:      Scaled(2, 1),
	})
	vx.render()

	got := vx.tw.buf.String()
	if n := strings.Count(got, "]66;s=2:w=1;A"); n != 1 {
		t.Errorf("emitted %d times, want once:\n%q", n, got)
	}
}

func TestADepartingMulticellCharacterIsErased(t *testing.T) {
	var out bytes.Buffer
	vx := newMulticellTestVaxis(&out, 12, 6)
	win := vx.testWindow()

	win.SetMulticell(1, 1, Cell{
		Character: Character{Grapheme: "A", Width: 1},
		Size:      Scaled(2, 1),
	})
	vx.render()
	vx.tw.buf.Reset()

	// Nothing staged this frame: the block has to be taken off the screen,
	// which means writing its owner cell so the terminal erases it.
	win.Clear()
	vx.render()

	if vx.screenLast.cell(1, 1).Grapheme == "A" {
		t.Error("the departed character is still in the last screen")
	}
	if got := vx.tw.buf.String(); got == "" {
		t.Error("removing a multicell character emitted nothing at all")
	}
}

// A cell written into a block takes the whole character away in the model, so
// the owner never claims a cell that now says something else.
func TestSetCellIntoABlockTakesTheWholeCharacterAway(t *testing.T) {
	vx := newMulticellTestVaxis(&bytes.Buffer{}, 10, 6)
	win := vx.testWindow()

	win.SetMulticell(1, 1, Cell{
		Character: Character{Grapheme: "A", Width: 1},
		Size:      Scaled(2, 1),
	})
	win.SetCell(2, 2, Cell{Character: Character{Grapheme: "X", Width: 1}})

	if c := vx.screenNext.cell(2, 2); c.Grapheme != "X" || c.Size != 0 {
		t.Errorf("the written cell = %+v, want a plain X", c)
	}
	for _, at := range [][2]int{{1, 1}, {2, 1}, {1, 2}} {
		c := vx.screenNext.cell(at[0], at[1])
		if c.Size.scaled() || c.Size.continuationCell() || c.Grapheme == "A" {
			t.Errorf("cell %d,%d still belongs to the block: %+v", at[0], at[1], c)
		}
	}
}

// Text landing on a lower row of a block on screen leaves the top left blank in
// both screens, so the row loop has nothing to write there. Only a write to
// the top left erases the character, which is why the erase is explicit.
func TestABlockWrittenOverBelowItsTopIsErasedFirst(t *testing.T) {
	out := &bytes.Buffer{}
	vx := newMulticellTestVaxis(out, 10, 6)
	win := vx.testWindow()

	block := Cell{Character: Character{Grapheme: "A", Width: 1}, Size: Scaled(2, 1)}
	win.SetMulticell(1, 1, block)
	vx.render()
	_, _ = vx.tw.Flush()

	out.Reset()
	win.Clear()
	win.SetMulticell(1, 1, block)
	win.SetCell(2, 2, Cell{Character: Character{Grapheme: "X", Width: 1}})
	vx.render()
	_, _ = vx.tw.Flush()

	stream := out.String()
	erase := strings.Index(stream, "\x1b[2;2H ")
	if erase < 0 {
		t.Fatalf("the block was never erased:\n%q", stream)
	}
	if x := strings.Index(stream, "X"); x >= 0 && x < erase {
		t.Errorf("X was written into the block before it was erased:\n%q", stream)
	}
}

func TestWithoutTheScaleKeyTheBlockIsStillReserved(t *testing.T) {
	// The whole degradation promise: the model claims the same cells either
	// way, so nothing shifts. Only the ink differs.
	if KittyOnlyBuild {
		// The tag folds the fallback arm out at compile time, which is the
		// point of it: pawbar always has a kitty.
		t.Skip("kittyonly builds always have the scale key")
	}
	var out bytes.Buffer
	vx := newMulticellTestVaxis(&out, 12, 6)
	vx.caps.textScale = false
	win := vx.testWindow()

	claimed := win.SetMulticell(1, 1, Cell{
		Character: Character{Grapheme: "A", Width: 1},
		Style:     Style{Foreground: IndexColor(2)},
		Size:      Scaled(2, 1),
	})
	if claimed != 2 {
		t.Fatalf("claimed %d columns without the scale key, want 2", claimed)
	}
	vx.render()

	got := vx.tw.buf.String()
	if strings.Contains(got, "]66;s=") {
		t.Errorf("the scale key went out to a terminal that cannot scale: %q", got)
	}
	if !strings.Contains(got, "A") {
		t.Errorf("the grapheme was not drawn at all: %q", got)
	}
	// The covered cells carry the owner's style, so the reserved block is the
	// right size and the right colour with the glyph simply drawn small.
	if c := vx.screenNext.cell(2, 1); c.Foreground != IndexColor(2) {
		t.Errorf("a covered cell lost the owner's style: %+v", c)
	}
}

func TestPrintScaledAdvancesByScaleTimesWidth(t *testing.T) {
	vx := newMulticellTestVaxis(&bytes.Buffer{}, 20, 6)
	win := vx.testWindow()

	col, rows := win.PrintScaled(0, Segment{Text: "AB", Size: Scaled(2, 1)})
	if col != 4 {
		t.Errorf("advanced %d columns for two scale-2 graphemes, want 4", col)
	}
	if rows != 2 {
		t.Errorf("claimed %d rows, want 2", rows)
	}
	if got := vx.screenNext.cell(2, 0); got.Grapheme != "B" {
		t.Errorf("the second grapheme is not at column 2: %+v", got)
	}
}

func TestPrintScaledStopsRatherThanScatteringWhenItRunsOut(t *testing.T) {
	vx := newMulticellTestVaxis(&bytes.Buffer{}, 5, 6)
	win := vx.testWindow()
	col, _ := win.PrintScaled(0, Segment{Text: "ABCD", Size: Scaled(2, 1)})
	if col != 4 {
		t.Errorf("advanced %d columns, want 4 before running out", col)
	}
	// The fourth grapheme did not fit anywhere, so it is nowhere.
	for c := 0; c < 5; c++ {
		if vx.screenNext.cell(c, 0).Grapheme == "D" {
			t.Errorf("a grapheme that did not fit was placed at column %d", c)
		}
	}
}

// A terminal without the scale key draws the glyph at its natural size, so it
// covers its own cell and nothing else. The rest of the block is ordinary
// cells, painted one at a time. Claiming them anyway leaves the cursor a
// column short of where the next write assumes it is, and everything after it
// on the row lands one cell to the left, over whatever was there before.
func TestAnUnscalableBlockClaimsOnlyTheCellItDrewIn(t *testing.T) {
	if KittyOnlyBuild {
		t.Skip("the kitty-only build has the scale key by construction")
	}
	out := &bytes.Buffer{}
	vx := newMulticellTestVaxis(out, 10, 4)
	vx.caps.textScale = false
	win := vx.testWindow()

	win.SetMulticell(0, 0, Cell{
		Character: Character{Grapheme: "A", Width: 1},
		Size:      Scaled(2, 1),
	})
	win.SetCell(2, 0, Cell{Character: Character{Grapheme: "X", Width: 1}})
	vx.render()
	_, _ = vx.tw.Flush()

	if got, want := replayRow(out.String(), 10), "A X       "; got != want {
		t.Errorf("the row reads %q, want %q", got, want)
	}
}

// replayRow walks an emitted stream and answers what the top row of the screen
// would say afterwards, which is the only way to tell where a character
// actually landed rather than what order it was written in.
func replayRow(stream string, cols int) string {
	row := []rune(strings.Repeat(" ", cols))
	col, line := 0, 0
	for i := 0; i < len(stream); {
		if stream[i] == 0x1b {
			j := i + 1
			if j < len(stream) && stream[j] == '[' {
				j++
			}
			params := j
			for j < len(stream) && (stream[j] == ';' || stream[j] == '?' || (stream[j] >= '0' && stream[j] <= '9')) {
				j++
			}
			if j < len(stream) && stream[j] == 'H' {
				if parts := strings.Split(stream[params:j], ";"); len(parts) == 2 {
					r, _ := strconv.Atoi(parts[0])
					c, _ := strconv.Atoi(parts[1])
					line, col = r-1, c-1
				}
			}
			i = j + 1
			continue
		}
		r, size := utf8.DecodeRuneInString(stream[i:])
		if line == 0 && col >= 0 && col < cols {
			row[col] = r
		}
		col++
		i += size
	}
	return string(row)
}

// A terminal that cannot be told how wide a grapheme is may not agree with
// what we measured, and an advance that is one column out slides the rest of
// the row over the last frame. Nothing after such a grapheme may depend on
// where the terminal thinks the cursor ended up.
func TestAnUnpinnableGraphemeDoesNotDecideWhereTheNextCellGoes(t *testing.T) {
	for name, explicitWidth := range map[string]bool{
		"without explicit width": false,
		"with explicit width":    true,
	} {
		t.Run(name, func(t *testing.T) {
			out := &bytes.Buffer{}
			vx := newMulticellTestVaxis(out, 12, 2)
			vx.caps.textScale = false
			vx.caps.explicitWidth = explicitWidth
			vx.caps.unicodeCore = true
			win := vx.testWindow()

			win.SetCell(0, 0, Cell{Character: Character{Grapheme: "\U0001F4AC", Width: 2}})
			win.SetCell(2, 0, Cell{Character: Character{Grapheme: "X", Width: 1}})
			vx.render()
			_, _ = vx.tw.Flush()

			stream := out.String()
			at := strings.Index(stream, "X")
			if at < 0 {
				t.Fatalf("X was never written: %q", stream)
			}
			// Either the width was pinned on the wire, or the next write says
			// out loud which column it belongs in.
			pinned := strings.Contains(stream, "\x1b]66;")
			positioned := strings.Contains(stream[:at], "\x1b[1;3H")
			if !pinned && !positioned {
				t.Errorf("X follows an unpinned grapheme with neither a width nor a position: %q", stream)
			}
			// The replay below reads printed text, which an OSC 66 payload is
			// not, so it is only meaningful where nothing was pinned.
			if pinned {
				return
			}
			if got, want := replayRow(stream, 12), "\U0001F4AC X         "; got != want {
				t.Errorf("the row reads %q, want %q", got, want)
			}
		})
	}
}

// Where the cursor ends up after a multicell character is the terminal's
// arithmetic: it claims s*w cells, and it is dropped or wrapped outright when
// that does not fit the line. Trusting it costs a whole row the moment the two
// disagree, so the next write says where it goes.
func TestTheWriteAfterAMulticellSaysWhereItGoes(t *testing.T) {
	out := &bytes.Buffer{}
	vx := newMulticellTestVaxis(out, 10, 4)
	vx.caps.textScale = true
	win := vx.testWindow()

	win.SetMulticell(0, 0, Cell{
		Character: Character{Grapheme: "A", Width: 1},
		Size:      Scaled(2, 1),
	})
	win.SetCell(2, 0, Cell{Character: Character{Grapheme: "X", Width: 1}})
	vx.render()
	_, _ = vx.tw.Flush()

	stream := out.String()
	at := strings.Index(stream, "X")
	if at < 0 {
		t.Fatal("the cell after the block was never written")
	}
	if !strings.Contains(stream[:at], "\x1b[1;3H") {
		t.Errorf("X was written without being placed first:\n%q", stream)
	}
}

// A multicell character that moves by less than its own height leaves its old
// top left under the new one's block. The row loop cannot write a covered cell,
// so unless the old character is erased outright the rows the new one does not
// cover keep showing a slice of it, and only a full repaint clears them.
func TestAMulticellThatMovedOntoItselfIsTakenAwayFirst(t *testing.T) {
	out := &bytes.Buffer{}
	vx := newMulticellTestVaxis(out, 10, 8)
	vx.caps.textScale = true
	win := vx.testWindow()

	block := Cell{Character: Character{Grapheme: "A", Width: 1}, Size: Scaled(3, 1)}
	win.SetMulticell(0, 4, block)
	vx.render()
	_, _ = vx.tw.Flush()

	// One row up, so the old block's top left is a continuation of the new.
	out.Reset()
	win.SetMulticell(0, 3, block)
	vx.render()
	_, _ = vx.tw.Flush()

	stream := out.String()
	erase := strings.Index(stream, "\x1b[5;1H ")
	drawn := strings.Index(stream, "\x1b]66;")
	if erase < 0 {
		t.Fatalf("the old block was never taken away:\n%q", stream)
	}
	if drawn >= 0 && erase > drawn {
		t.Errorf("the old block was taken away after the new one was drawn:\n%q", stream)
	}
}
