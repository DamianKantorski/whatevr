package vaxis

import (
	"strings"

	"github.com/rockorager/go-uucode"
)

// Window is a Window with an offset from an optional parent and a specified
// size. A Window can be instantiated directly, however the provided constructor
// methods are recommended as they will enforce size constraints
type Window struct {
	// Vx is a reference to the [Vx] instance
	Vx *Vaxis
	// Parent is a reference to a parent [Window], if nil then the offsets
	// and size will be relative to the underlying terminal window
	Parent *Window
	Column int // col offset from parent
	Row    int // row offset from parent
	Width  int // width of the surface, in cols
	Height int // height of the surface, in rows
}

// Window returns the root drawing window for the surface currently owned by
// Vaxis. In alternate-screen mode this is the full terminal screen. In
// primary-screen mode this is the live region surface. Child windows can be
// created from the returned Window.
func (vx *Vaxis) Window() Window {
	vx.mu.Lock()
	w, h := vx.screenNext.size()
	vx.mu.Unlock()
	return Window{
		Row:    0,
		Column: 0,
		Width:  w,
		Height: h,
		Vx:     vx,
	}
}

// New creates a new child Window with an offset relative to the parent window
func (win Window) New(col, row, cols, rows int) Window {
	newWin := Window{
		Row:    row,
		Column: col,
		Width:  cols,
		Height: rows,
		Parent: &win,

		Vx: win.Vx,
	}
	w, h := win.Size()

	switch {
	case cols < 0:
		newWin.Width = w - col
	case cols+col > w:
		newWin.Width = w - col
	}

	switch {
	case rows < 0:
		newWin.Height = h - row
	case rows+row > h:
		newWin.Height = h - row
	}
	return newWin
}

// Size returns the visible size of the Window in character cells.
func (win Window) Size() (width int, height int) {
	return win.Width, win.Height
}

// SetCell is used to place data at the given cell location.  Note that since
// the Window doesn't retain this data, if the location is outside of the
// visible area, it is simply discarded.
func (win Window) SetCell(col int, row int, cell Cell) {
	if row >= win.Height || col >= win.Width {
		return
	}
	if row < 0 || col < 0 {
		return
	}

	vx := win.Vx
	w := &win
	for {
		col += w.Column
		row += w.Row
		if w.Vx != nil {
			vx = w.Vx
		}
		if w.Parent == nil {
			break
		}
		w = w.Parent
		if row >= w.Height || col >= w.Width {
			return
		}
		if row < 0 || col < 0 {
			return
		}
	}
	if vx == nil || vx.screenNext == nil {
		return
	}
	if row >= vx.screenNext.rows || col >= vx.screenNext.cols {
		return
	}
	if row < 0 || col < 0 {
		return
	}
	// A cell a multicell character covers is not ours to overwrite one cell at
	// a time. Leaving the owner claiming a cell that now says something else
	// puts the model out of step with the screen, and the terminal then moves
	// the cursor past the whole character rather than into it, so the rest of
	// that row lands s*w columns right of where the model believes it did.
	// Take the character away whole and let this cell stand on its own.
	if prev := vx.screenNext.cell(col, row); prev.Size.scaled() || prev.Size.continuationCell() {
		vx.screenNext.clearMulticellAt(col, row)
	}
	// Sizing is set with [Window.SetMulticell] and nowhere else, so there is
	// exactly one way a multicell character can come into being and exactly
	// one place that has to get the bookkeeping right.
	cell.Size = 0
	vx.screenNext.setCellDirect(col, row, cell)
}

// resolve walks a window's parents to an absolute screen position, answering
// whether the cell is on screen at all.
func (win Window) resolve(col int, row int) (*Vaxis, int, int, bool) {
	if row >= win.Height || col >= win.Width || row < 0 || col < 0 {
		return nil, 0, 0, false
	}
	vx := win.Vx
	w := &win
	for {
		col += w.Column
		row += w.Row
		if w.Vx != nil {
			vx = w.Vx
		}
		if w.Parent == nil {
			break
		}
		w = w.Parent
		if row >= w.Height || col >= w.Width || row < 0 || col < 0 {
			return nil, 0, 0, false
		}
	}
	if vx == nil || vx.screenNext == nil {
		return nil, 0, 0, false
	}
	if row >= vx.screenNext.rows || col >= vx.screenNext.cols || row < 0 || col < 0 {
		return nil, 0, 0, false
	}
	return vx, col, row, true
}

// SetMulticell places a scaled grapheme with its top left at col,row.
//
// It claims cell.Size.Cells() cells, stamping the covered ones as
// continuations of this one, and returns the columns claimed. It claims
// nothing and returns 0 when the block does not fit on the screen, when any
// covered cell holds a sixel, or at scale above 1 in primary screen mode.
//
// The bounds check is not politeness. A terminal discards a multicell
// character that does not fit, so a block overhanging the bottom would simply
// vanish; one overhanging the right margin would wrap, because vaxis leaves
// autowrap on, and take the rest of the frame with it.
func (win Window) SetMulticell(col int, row int, cell Cell) int {
	vx, scol, srow, ok := win.resolve(col, row)
	if !ok {
		return 0
	}

	measured := cell.Width
	if measured == 0 {
		measured = vx.characterWidth(cell.Grapheme)
	}
	cols, rows := cell.Size.Cells(measured)
	if cols < 1 {
		cols = 1
	}
	if rows < 1 {
		rows = 1
	}

	// An ordinary cell is just a cell.
	if cols == measured && rows == 1 && !cell.Size.scaled() {
		win.SetCell(col, row, cell)
		return measured
	}

	// renderPrimary appends a row at a time through EncodeCells, which knows
	// nothing about OSC 66. A character spanning rows cannot be expressed
	// that way at all.
	if rows > 1 && vx.primaryScreen != nil {
		return 0
	}

	if scol+cols > vx.screenNext.cols || srow+rows > vx.screenNext.rows {
		return 0
	}
	// The block must fit inside the window it was asked for too, or a pane
	// would paint over its neighbour.
	if col+cols > win.Width || row+rows > win.Height {
		return 0
	}

	for dy := 0; dy < rows; dy++ {
		for dx := 0; dx < cols; dx++ {
			if vx.screenNext.cell(scol+dx, srow+dy).sixel {
				return 0
			}
		}
	}

	// Anything already here goes first, whole characters at a time.
	for dy := 0; dy < rows; dy++ {
		for dx := 0; dx < cols; dx++ {
			vx.screenNext.clearMulticellAt(scol+dx, srow+dy)
		}
	}

	cell.Width = measured
	vx.screenNext.setCellDirect(scol, srow, cell)
	for dy := 0; dy < rows; dy++ {
		for dx := 0; dx < cols; dx++ {
			if dx == 0 && dy == 0 {
				continue
			}
			vx.screenNext.setCellDirect(scol+dx, srow+dy, Cell{
				Character: Character{Grapheme: " ", Width: 1},
				// The owner's style rides every covered cell: it makes a
				// style change propagate into the damage pass, and it is
				// what paints the reserved block correctly on a terminal
				// that cannot scale.
				Style: cell.Style,
				Size:  continuationAt(dx, dy),
			})
		}
	}
	vx.screenNext.multicell = true
	return cols
}

// SetStyle changes the style at a given location, leaving the text in place.
func (win Window) SetStyle(col int, row int, style Style) {
	if row >= win.Height || col >= win.Width {
		return
	}
	if row < 0 || col < 0 {
		return
	}

	vx := win.Vx
	w := &win
	for {
		col += w.Column
		row += w.Row
		if w.Vx != nil {
			vx = w.Vx
		}
		if w.Parent == nil {
			break
		}
		w = w.Parent
		if row >= w.Height || col >= w.Width {
			return
		}
		if row < 0 || col < 0 {
			return
		}
	}
	if vx == nil || vx.screenNext == nil {
		return
	}
	if row >= vx.screenNext.rows || col >= vx.screenNext.cols {
		return
	}
	if row < 0 || col < 0 {
		return
	}
	vx.screenNext.setStyleDirect(col, row, style)
}

// ShowCursor shows the cursor at colxrow, relative to this Window's location
func (win Window) ShowCursor(col int, row int, style CursorStyle) {
	col += win.Column
	row += win.Row
	if win.Parent == nil {
		win.Vx.ShowCursor(col, row, style)
		return
	}
	win.Parent.ShowCursor(col, row, style)
}

// Fill completely fills the Window with the provided cell
// Fill writes cell to every cell of the window.
//
// Resolved twice rather than per cell: both corners go through the same
// ancestors, so clamping them clamps the rectangle between them, and the rest
// is a row at a time into the buffer. Fill is how a pane paints its ground,
// which is most of the cells written in a frame.
func (win Window) Fill(cell Cell) {
	cols, rows := win.Size()
	if cols <= 0 || rows <= 0 {
		return
	}
	vx, col0, row0, ok := win.resolve(0, 0)
	if !ok {
		return
	}
	_, colN, rowN, ok := win.resolve(cols-1, rows-1)
	if !ok {
		// An ancestor cuts this window short somewhere the two corners do not
		// agree about. Rare, and not worth a second clamping rule.
		for row := 0; row < rows; row += 1 {
			for col := 0; col < cols; col += 1 {
				win.SetCell(col, row, cell)
			}
		}
		return
	}

	// Sizing is set with [Window.SetMulticell] and nowhere else.
	cell.Size = 0
	s := vx.screenNext
	width := colN - col0 + 1
	for row := row0; row <= rowN; row += 1 {
		line := s.buf[s.index(col0, row):][:width]
		for i := range line {
			line[i] = cell
		}
	}
}

// returns the Origin of the window, column x row, 0-indexed
func (win Window) Origin() (int, int) {
	w := win
	col := 0
	row := 0
	for {
		col += w.Column
		row += w.Row
		if w.Parent == nil {
			return col, row
		}
		w = *w.Parent
	}
}

// Clear fills the Window with spaces with the default colors and removes all
// graphics placements
func (win Window) Clear() {
	// We fill with a \x00 cell to differentiate between eg a text input
	// space and a cleared cell. \x00 is rendered as a space, but the
	// internal model will differentiate
	win.Fill(Cell{Character: Character{" ", 1}, Style: Style{}})
	win.Vx.BeginGraphicsFrame()
}

// Print prints [Segment]s, with each block having a given style. Text will be
// wrapped, line breaks will begin a new line at the first column of the surface.
// If the text overflows the height of the surface then only the top portion
// will be shown
func (win Window) Print(segs ...Segment) (col int, row int) {
	cols, rows := win.Size()
	for _, seg := range segs {
		it := NewCharacterIterator(seg.Text)
		for char, ok := it.Next(); ok; char, ok = it.Next() {
			if strings.ContainsRune(char.Grapheme, '\n') {
				col = 0
				row += 1
				continue
			}
			if row > rows {
				return col, row
			}
			if !win.Vx.caps.unicodeCore || !win.Vx.caps.explicitWidth {
				// characterWidth will cache the result
				char.Width = win.Vx.characterWidth(char.Grapheme)
			}
			cell := Cell{
				Character: char,
				Style:     seg.Style,
			}
			win.SetCell(col, row, cell)
			col += char.Width
			if col >= cols {
				row += 1
				col = 0
			}
		}
	}
	return col, row
}

// PrintTruncate prints a single line of text to the specified row. If the text is
// wider than the width of the window, the line will be truncated with "…":
//
//	"This line has mo…"
//
// If the row is outside the bounds of the window, nothing will be printed
// PrintTruncate prints segments on one row, cutting the tail off with an
// ellipsis rather than wrapping. It returns the column it advanced to, which
// is the width it drew: the measurement is already done in here, and a caller
// that asks for it again pays for every grapheme twice.
func (win Window) PrintTruncate(row int, segs ...Segment) int {
	cols, rows := win.Size()
	if row < 0 || row >= rows || cols <= 0 {
		return 0
	}

	type printCell struct {
		char  Character
		style Style
	}

	truncator := Character{
		Grapheme: "…",
		Width:    1,
	}
	col := 0
	var pending printCell
	havePending := false
	flush := func(cell printCell, more bool) bool {
		w := cell.char.Width
		if col+w > cols {
			ellipsisCol := col
			if ellipsisCol > cols-truncator.Width {
				ellipsisCol = cols - truncator.Width
			}
			win.SetCell(ellipsisCol, row, Cell{
				Character: truncator,
				Style:     cell.style,
			})
			col = ellipsisCol + truncator.Width
			return false
		}
		if more && col+w >= cols {
			win.SetCell(cols-truncator.Width, row, Cell{
				Character: truncator,
				Style:     cell.style,
			})
			col = cols
			return false
		}
		win.SetCell(col, row, Cell{
			Character: cell.char,
			Style:     cell.style,
		})
		col += w
		return true
	}

	for _, seg := range segs {
		it := NewCharacterIterator(seg.Text)
		for char, ok := it.Next(); ok; char, ok = it.Next() {
			if !win.Vx.caps.unicodeCore || !win.Vx.caps.explicitWidth {
				// characterWidth will cache the result
				char.Width = win.Vx.characterWidth(char.Grapheme)
			}
			cell := printCell{
				char:  char,
				style: seg.Style,
			}
			if havePending && !flush(pending, true) {
				return col
			}
			pending = cell
			havePending = true
		}
	}
	if havePending {
		flush(pending, false)
	}
	return col
}

// Println prints a single line of text to the specified row. If the text is
// wider than the width of the window, the line will be truncated with "…":
//
//	"This line has mo…"
//
// If the row is outside the bounds of the window, nothing will be printed
func (win Window) Println(row int, segs ...Segment) {
	cols, rows := win.Size()
	if row >= rows {
		return
	}
	col := 0
	for _, seg := range segs {
		it := NewCharacterIterator(seg.Text)
		for char, ok := it.Next(); ok; char, ok = it.Next() {
			if !win.Vx.caps.unicodeCore || !win.Vx.caps.explicitWidth {
				// characterWidth will cache the result
				char.Width = win.Vx.characterWidth(char.Grapheme)
			}
			w := char.Width
			if col+w > cols {
				return
			}
			cell := Cell{
				Character: char,
				Style:     seg.Style,
			}
			win.SetCell(col, row, cell)
			col += w
		}
	}
}

// Wrap uses unicode line break logic to wrap text. this is expensive, but
// has good results
func (win Window) Wrap(segs ...Segment) (col int, row int) {
	cols, rows := win.Size()
	width := func(char *Character) {
		if !win.Vx.caps.unicodeCore || !win.Vx.caps.explicitWidth {
			// characterWidth will cache the result
			char.Width = win.Vx.characterWidth(char.Grapheme)
		}
	}
	emit := func(char Character, style Style) {
		if hasTrailingLineBreakInString(char.Grapheme) {
			row += 1
			col = 0
			return
		}
		cell := Cell{
			Character: char,
			Style:     style,
		}
		win.SetCell(col, row, cell)
		col += char.Width
		if col >= cols {
			row += 1
			col = 0
		}
	}
	for _, seg := range segs {
		rest := seg.Text
		for len(rest) > 0 {
			if row >= rows {
				break
			}
			lineIt := uucode.NewLineIterator(rest)
			lineSegment, ok := lineIt.Next()
			if !ok {
				break
			}
			segment := rest[lineSegment.Start:lineSegment.End]
			rest = rest[lineSegment.End:]
			var buffered [64]Character
			chars := buffered[:0]
			total := 0
			tooWide := false
			overflow := false
			charIt := NewCharacterIterator(segment)
			for char, ok := charIt.Next(); ok; char, ok = charIt.Next() {
				width(&char)
				total += char.Width
				if tooWide {
					emit(char, seg.Style)
					continue
				}
				if !overflow && total > cols {
					tooWide = true
					for _, bufferedChar := range chars {
						emit(bufferedChar, seg.Style)
					}
					emit(char, seg.Style)
					continue
				}
				if len(chars) == cap(chars) {
					overflow = true
					continue
				}
				chars = append(chars, char)
			}
			if tooWide {
				continue
			}
			if total <= cols && total+col > cols {
				col = 0
				row += 1
			}
			if overflow {
				charIt = NewCharacterIterator(segment)
				for char, ok := charIt.Next(); ok; char, ok = charIt.Next() {
					width(&char)
					emit(char, seg.Style)
				}
				continue
			}
			for _, char := range chars {
				emit(char, seg.Style)
			}
		}
	}
	return col, row
}

// PrintScaled prints one line of segments with its top row at row, honouring
// each segment's [Segment.Size].
//
// It does not wrap: a segment that does not fit is dropped rather than moved,
// because wrapping arithmetic that is right for a one-row glyph is wrong for
// one that is three rows tall. It returns the columns printed and the rows the
// line claimed, which is the tallest scale that actually went down.
//
// [Window.Print] and the rest deliberately ignore Segment.Size. Teaching them
// about it would mean teaching Wrap that a row is not always one row, and that
// is a hot path for callers who will never scale anything.
func (win Window) PrintScaled(row int, segs ...Segment) (col int, rows int) {
	rows = 1
	for _, seg := range segs {
		it := NewCharacterIterator(seg.Text)
		for {
			cluster, ok := it.Next()
			if !ok {
				break
			}
			if cluster.Grapheme == "\n" {
				continue
			}
			// Width 0 means vaxis measures it, which SetMulticell does with
			// the terminal's own rules.
			cluster.Width = 0
			cell := Cell{
				Character: cluster,
				Style:     seg.Style,
				Size:      seg.Size,
			}
			claimed := win.SetMulticell(col, row, cell)
			if claimed == 0 {
				// It did not fit. Everything after it on this line is in
				// the same position, so stop rather than scatter.
				return col, rows
			}
			col += claimed
			if s := seg.Size.Scale(); s > rows {
				rows = s
			}
		}
	}
	return col, rows
}
