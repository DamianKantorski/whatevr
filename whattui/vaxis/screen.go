package vaxis

type screen struct {
	buf  []Cell
	rows int
	cols int
	// multicell records that a multicell character has been staged since the
	// last resize, and gates the damage pre-pass in render.
	//
	// Sticky on purpose. A refcount maintained per cell would drift, because
	// Clear fills through SetCell, setStyleDirect bypasses entirely and
	// resize reallocates; a stale true costs one diff pass, a stale false
	// corrupts the screen.
	multicell bool
}

func newScreen() *screen {
	std := &screen{}
	return std
}

func (s *screen) size() (cols int, rows int) {
	return s.cols, s.rows
}

// resize resizes the stdsurface based on a SIGWINCH
func (s *screen) resize(cols int, rows int) {
	s.buf = make([]Cell, rows*cols)
	s.rows = rows
	s.cols = cols
	s.multicell = false
}

func (s *screen) index(col int, row int) int {
	return row*s.cols + col
}

func (s *screen) row(row int) []Cell {
	start := row * s.cols
	return s.buf[start : start+s.cols]
}

func (s *screen) cell(col int, row int) Cell {
	return s.buf[s.index(col, row)]
}

func (s *screen) setCellDirect(col int, row int, text Cell) {
	s.buf[s.index(col, row)] = text
}

func (s *screen) setStyleDirect(col int, row int, style Style) {
	s.buf[s.index(col, row)].Style = style
}

// Set a cell at col, row
func (s *screen) setCell(col int, row int, text Cell) {
	if col < 0 || row < 0 {
		return
	}
	if col >= s.cols {
		return
	}
	if row >= s.rows {
		return
	}
	s.setCellDirect(col, row, text)
}

// clearMulticellAt erases the whole multicell character covering col,row,
// footprint and all.
//
// Overwriting the top left cell of a multicell character erases the character,
// so a block that lands on an existing one has to take all of it: leaving the
// old owner behind would have it emit and eat cells the new one needs.
func (s *screen) clearMulticellAt(col int, row int) {
	if col < 0 || row < 0 || col >= s.cols || row >= s.rows {
		return
	}
	cur := s.cell(col, row)
	ownerCol, ownerRow := col, row
	if dx, dy, ok := cur.Size.continuation(); ok {
		ownerCol, ownerRow = col-dx, row-dy
	}
	if ownerCol < 0 || ownerRow < 0 || ownerCol >= s.cols || ownerRow >= s.rows {
		return
	}
	owner := s.cell(ownerCol, ownerRow)
	if owner.Size.continuationCell() {
		return
	}
	cols, rows := owner.Size.Cells(owner.Width)
	if cols <= 1 && rows <= 1 {
		return
	}
	for dy := 0; dy < rows; dy++ {
		for dx := 0; dx < cols; dx++ {
			c, r := ownerCol+dx, ownerRow+dy
			if c >= s.cols || r >= s.rows {
				continue
			}
			s.setCellDirect(c, r, Cell{})
		}
	}
}
