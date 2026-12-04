package vaxis

import (
	"bytes"
	"strings"
	"testing"
	"unsafe"
)

// TestCellStaysInItsWord is the constraint the whole encoding exists to
// satisfy. Cell is compared with == for every cell of every frame, and the
// bar's render loop is sensitive to its size; TextSize was made one word so it
// lands in padding Cell already had. If this fails, the encoding grew and the
// hot loop got slower.
func TestCellStaysInItsWord(t *testing.T) {
	type before struct {
		Character
		Style
		sixel bool
	}
	if got, want := unsafe.Sizeof(Cell{}), unsafe.Sizeof(before{}); got != want {
		t.Errorf("Cell is %d bytes, was %d: TextSize no longer fits the padding", got, want)
	}
}

func TestZeroTextSizeIsAnOrdinaryCell(t *testing.T) {
	var z TextSize
	if z.scaled() {
		t.Error("the zero value asks for scaling")
	}
	if z.continuationCell() {
		t.Error("the zero value is a continuation")
	}
	if z.Scale() != 1 {
		t.Errorf("Scale = %d, want 1", z.Scale())
	}
	if z.Width() != 0 {
		t.Errorf("Width = %d, want 0", z.Width())
	}
	cols, rows := z.Cells(2)
	if cols != 2 || rows != 1 {
		t.Errorf("Cells(2) = %d,%d, want 2,1", cols, rows)
	}
}

func TestTextSizeRoundTrips(t *testing.T) {
	for scale := 1; scale <= MaxTextScale; scale++ {
		for width := 0; width <= MaxTextWidth; width++ {
			ts := Scaled(scale, width)
			if got := ts.Scale(); got != scale {
				t.Fatalf("scale %d width %d: Scale = %d", scale, width, got)
			}
			if got := ts.Width(); got != width {
				t.Fatalf("scale %d width %d: Width = %d", scale, width, got)
			}
			if ts.continuationCell() {
				t.Fatalf("scale %d width %d looks like a continuation", scale, width)
			}
		}
	}
}

func TestFractionRoundTripsAndRejectsNonsense(t *testing.T) {
	ts := Scaled(2, 1).Fraction(1, 2)
	if n, d := ts.Fractional(); n != 1 || d != 2 {
		t.Errorf("Fractional = %d/%d, want 1/2", n, d)
	}
	if ts.Scale() != 2 || ts.Width() != 1 {
		t.Error("a fraction disturbed the scale or width")
	}
	// A denominator that does not exceed the numerator would be bigger, not
	// smaller, which the protocol does not allow.
	for _, bad := range [][2]int{{2, 2}, {3, 1}, {0, 2}, {1, 99}} {
		if n, d := Scaled(1, 1).Fraction(bad[0], bad[1]).Fractional(); n != 0 || d != 0 {
			t.Errorf("Fraction(%d,%d) = %d/%d, want it dropped", bad[0], bad[1], n, d)
		}
	}
}

func TestAlignmentRoundTrips(t *testing.T) {
	ts := Scaled(3, 2).Fraction(1, 3).Align(VAlignCentre, HAlignRight)
	v, h := ts.Alignment()
	if v != VAlignCentre || h != HAlignRight {
		t.Errorf("Alignment = %v,%v, want centre,right", v, h)
	}
	if n, d := ts.Fractional(); n != 1 || d != 3 {
		t.Errorf("alignment disturbed the fraction: %d/%d", n, d)
	}
	if ts.Scale() != 3 || ts.Width() != 2 {
		t.Error("alignment disturbed the scale or width")
	}
}

func TestCellsIsTheBlockAGraphemeClaims(t *testing.T) {
	tests := []struct {
		ts           TextSize
		measured     int
		wantC, wantR int
	}{
		{Scaled(1, 0), 1, 1, 1},
		{Scaled(1, 0), 2, 2, 1}, // a wide grapheme vaxis measured
		{Scaled(2, 1), 1, 2, 2},
		{Scaled(3, 2), 1, 6, 3},
		{Scaled(7, 7), 1, 49, 7}, // the largest block the protocol allows
		{Scaled(2, 0), 2, 4, 2},  // scale times the measured width
	}
	for _, tc := range tests {
		c, r := tc.ts.Cells(tc.measured)
		if c != tc.wantC || r != tc.wantR {
			t.Errorf("Cells(%d) on %v = %d,%d, want %d,%d",
				tc.measured, tc.ts, c, r, tc.wantC, tc.wantR)
		}
	}
}

func TestContinuationRoundTripsEveryOffsetABlockCanHave(t *testing.T) {
	// The largest block is 7x7 scale on width 7: 49 columns and 7 rows, so
	// every offset in that range has to survive the encoding.
	for dy := 0; dy < MaxTextScale; dy++ {
		for dx := 0; dx < MaxTextScale*MaxTextWidth; dx++ {
			ts := continuationAt(dx, dy)
			gx, gy, ok := ts.continuation()
			if !ok {
				t.Fatalf("continuationAt(%d,%d) does not read as one", dx, dy)
			}
			if gx != dx || gy != dy {
				t.Fatalf("continuationAt(%d,%d) round tripped to %d,%d", dx, dy, gx, gy)
			}
			if ts.scaled() {
				t.Fatalf("continuationAt(%d,%d) asks to be drawn scaled", dx, dy)
			}
		}
	}
}

func TestScaleAndWidthClampRatherThanWrap(t *testing.T) {
	// Out of range has to saturate: wrapping would silently turn a scale of 8
	// into a scale of 1 and the layout would be wrong with nothing to show
	// for it.
	if got := Scaled(99, 99); got.Scale() != MaxTextScale || got.Width() != MaxTextWidth {
		t.Errorf("Scaled(99,99) = scale %d width %d", got.Scale(), got.Width())
	}
	if got := Scaled(-5, -5); got.Scale() != 1 || got.Width() != 0 {
		t.Errorf("Scaled(-5,-5) = scale %d width %d", got.Scale(), got.Width())
	}
}

func TestScaledReportsWhenTheScaleKeyIsNeeded(t *testing.T) {
	if Scaled(1, 3).scaled() {
		t.Error("an explicit width alone does not need the scale key")
	}
	if !Scaled(2, 1).scaled() {
		t.Error("a scale of 2 needs the scale key")
	}
	if !Scaled(1, 1).Fraction(1, 2).scaled() {
		t.Error("a fraction needs the scale key")
	}
}

func TestWriteTextSizeGoldenStrings(t *testing.T) {
	tests := []struct {
		name     string
		size     TextSize
		measured int
		want     string
	}{
		{"scale only", Scaled(2, 1), 1, "\x1b]66;s=2:w=1;A\x1b\\"},
		{"scale and width", Scaled(3, 2), 1, "\x1b]66;s=3:w=2;A\x1b\\"},
		{"fraction", Scaled(1, 1).Fraction(1, 2), 1, "\x1b]66;s=1:w=1:n=1:d=2;A\x1b\\"},
		{
			"fraction with alignment",
			Scaled(3, 2).Fraction(1, 3).Align(VAlignCentre, HAlignRight),
			1,
			"\x1b]66;s=3:w=2:n=1:d=3:v=2:h=1;A\x1b\\",
		},
		// Width 0 means "as vaxis measured it", and the measured width is
		// what goes on the wire. Never w=0: the cursor advance has to be
		// knowable here, not only in the terminal.
		{"width from the measurement", Scaled(2, 0), 2, "\x1b]66;s=2:w=2;A\x1b\\"},
		{"alignment without a fraction is dropped",
			Scaled(2, 1).Align(VAlignCentre, HAlignRight), 1, "\x1b]66;s=2:w=1;A\x1b\\"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			var out bytes.Buffer
			vx := newWriterTestVaxis(&out)
			vx.tw.writeTextSize(tc.size, tc.measured, "A")
			// The writer hides the cursor on the first write of a frame.
			got := strings.TrimPrefix(vx.tw.buf.String(), "\x1b[?25l")
			if got != tc.want {
				t.Errorf("got  %q\nwant %q", got, tc.want)
			}
		})
	}
}

func TestWriteTextSizeAlwaysCarriesAWidth(t *testing.T) {
	// w=0 would leave the width up to the terminal, and then scale*width is
	// unknowable here and the column arithmetic in the render loop is wrong.
	for measured := 0; measured <= 3; measured++ {
		var out bytes.Buffer
		vx := newWriterTestVaxis(&out)
		vx.tw.writeTextSize(Scaled(2, 0), measured, "A")
		got := strings.TrimPrefix(vx.tw.buf.String(), "\x1b[?25l")
		if !contains(got, ":w=") || contains(got, ":w=0;") {
			t.Errorf("measured %d produced %q", measured, got)
		}
	}
}

func TestTextScaleImpliesExplicitWidth(t *testing.T) {
	// The two are one capability with two halves. A quirk that turns the
	// width key off has to take the scale key with it, or a state that cannot
	// happen becomes reachable and the render loop trusts it.
	vx := &Vaxis{}
	vx.caps.textScale = true
	vx.caps.explicitWidth = false
	vx.normaliseTextSizing()
	if vx.caps.textScale {
		t.Error("textScale survived explicitWidth being turned off")
	}

	vx.caps.explicitWidth = true
	vx.caps.textScale = true
	vx.normaliseTextSizing()
	if !vx.caps.textScale {
		t.Error("normalising cleared a coherent pair")
	}
}
