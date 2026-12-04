package vaxis

// TextSize is the OSC 66 text sizing metadata for a cell: how many cells a
// grapheme claims, and how it is drawn inside them.
//
// The zero value is an ordinary one-cell-tall grapheme measured the way vaxis
// measures everything else, so a cell that never asked for sizing behaves
// exactly as it did before this existed.
//
// One word, so [Cell] stays comparable and fits in the padding it already had.
// The encoding is not part of the API.
type TextSize uint32

const (
	// MaxTextScale is the largest scale the protocol allows.
	MaxTextScale = 7
	// MaxTextWidth is the largest explicit width the protocol allows.
	MaxTextWidth = 7
	// maxTextFraction bounds the numerator and denominator.
	maxTextFraction = 15
)

// Owner layout. A continuation cell reuses the low bits for its offset back to
// the owner, which is why bit 31 has to be read first.
const (
	tsScaleShift  = 0  // scale - 1, 3 bits
	tsWidthShift  = 3  // width, 3 bits
	tsNumShift    = 6  // numerator, 4 bits
	tsDenShift    = 10 // denominator, 4 bits
	tsVAlignShift = 14 // 2 bits
	tsHAlignShift = 16 // 2 bits

	tsDXShift = 0 // continuation: columns back to the owner, 6 bits
	tsDYShift = 6 // continuation: rows up to the owner, 3 bits

	tsContinuation = 1 << 31
)

// VerticalAlign positions a fractionally scaled glyph in the cells it claims.
type VerticalAlign uint8

const (
	VAlignTop VerticalAlign = iota
	VAlignBottom
	VAlignCentre
)

// HorizontalAlign positions a fractionally scaled glyph in the cells it claims.
type HorizontalAlign uint8

const (
	HAlignLeft HorizontalAlign = iota
	HAlignRight
	HAlignCentre
)

// Scaled returns a TextSize making a grapheme scale cells tall and scale*width
// cells wide.
//
// scale clamps to 1..7 and width to 0..7. A width of 0 means "as wide as vaxis
// measures the grapheme"; vaxis resolves that at render time and never puts
// w=0 on the wire, because a width only the terminal knows makes the cursor
// advance unknowable and there goes the column arithmetic.
func Scaled(scale int, width int) TextSize {
	scale = clampInt(scale, 1, MaxTextScale)
	width = clampInt(width, 0, MaxTextWidth)
	return TextSize(uint32(scale-1)<<tsScaleShift | uint32(width)<<tsWidthShift)
}

// Fraction draws the glyph at num/den of its size without changing the cells
// it claims, which is how text gets smaller than one cell. den must exceed
// num; anything else drops the fraction.
func (t TextSize) Fraction(num int, den int) TextSize {
	if t.continuationCell() {
		return t
	}
	if num <= 0 || den <= num || den > maxTextFraction || num > maxTextFraction {
		return t &^ (TextSize(maxTextFraction)<<tsNumShift | TextSize(maxTextFraction)<<tsDenShift)
	}
	t &^= TextSize(maxTextFraction)<<tsNumShift | TextSize(maxTextFraction)<<tsDenShift
	return t | TextSize(num)<<tsNumShift | TextSize(den)<<tsDenShift
}

// Align positions a fractionally scaled glyph inside the cells it claims. It
// has no effect without a fraction.
func (t TextSize) Align(v VerticalAlign, h HorizontalAlign) TextSize {
	if t.continuationCell() {
		return t
	}
	t &^= TextSize(3)<<tsVAlignShift | TextSize(3)<<tsHAlignShift
	return t | TextSize(v&3)<<tsVAlignShift | TextSize(h&3)<<tsHAlignShift
}

// Scale is how many cells tall the grapheme is, at least 1.
func (t TextSize) Scale() int {
	if t.continuationCell() {
		return 1
	}
	return int(t>>tsScaleShift&0x7) + 1
}

// Width is the explicit width in cells, or 0 for "as vaxis measures it".
func (t TextSize) Width() int {
	if t.continuationCell() {
		return 0
	}
	return int(t >> tsWidthShift & 0x7)
}

// Fractional reports the numerator and denominator, both zero when unset.
func (t TextSize) Fractional() (num int, den int) {
	if t.continuationCell() {
		return 0, 0
	}
	return int(t >> tsNumShift & maxTextFraction), int(t >> tsDenShift & maxTextFraction)
}

// Alignment reports how a fractional glyph sits in its cells.
func (t TextSize) Alignment() (VerticalAlign, HorizontalAlign) {
	if t.continuationCell() {
		return VAlignTop, HAlignLeft
	}
	return VerticalAlign(t >> tsVAlignShift & 3), HorizontalAlign(t >> tsHAlignShift & 3)
}

// Cells reports the block a grapheme of the given measured width claims:
// scale*width cells across and scale cells down.
func (t TextSize) Cells(measured int) (cols int, rows int) {
	w := t.Width()
	if w == 0 {
		w = measured
	}
	if w < 1 {
		w = 1
	}
	s := t.Scale()
	return s * w, s
}

// scaled reports whether this cell needs the OSC 66 scale key at all.
func (t TextSize) scaled() bool {
	if t.continuationCell() {
		return false
	}
	num, _ := t.Fractional()
	return t.Scale() > 1 || num > 0
}

// continuationCell reports whether this cell is covered by a multicell
// character that owns some other cell.
func (t TextSize) continuationCell() bool { return t&tsContinuation != 0 }

// continuation returns the offset back to the owning cell.
func (t TextSize) continuation() (dx int, dy int, ok bool) {
	if !t.continuationCell() {
		return 0, 0, false
	}
	return int(t >> tsDXShift & 0x3f), int(t >> tsDYShift & 0x7), true
}

// continuationAt builds the marker for a cell dx columns right and dy rows
// below the character that owns it.
func continuationAt(dx int, dy int) TextSize {
	return tsContinuation | TextSize(dx&0x3f)<<tsDXShift | TextSize(dy&0x7)<<tsDYShift
}

func clampInt(v, lo, hi int) int {
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}
