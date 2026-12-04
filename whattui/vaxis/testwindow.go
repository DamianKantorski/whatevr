package vaxis

import "sort"

// NewOffscreenWindow returns a window backed by nothing but a cell buffer: no
// tty, no terminal, no rendering. Layout code that has to draw in order to be
// tested can draw into one of these and then read the cells back with
// [Window.Vx].Cell.
//
// Not a terminal. [Vaxis.Render] and anything else that writes escapes will
// not work on it.
func NewOffscreenWindow(cols int, rows int) Window {
	return NewOffscreenWindowPixels(cols, rows, 0, 0)
}

// NewOffscreenWindowPixels is an offscreen window that also knows how many
// pixels a cell is, which is what anything drawing in pixels rather than in
// cells measures off. Without it such a surface has nothing to size itself
// against and draws nothing, so a test of one has to say.
func NewOffscreenWindowPixels(cols int, rows int, cellW int, cellH int) Window {
	vx := &Vaxis{
		screenNext: newScreen(),
		screenLast: newScreen(),
		charCache:  make(map[string]int),
		winSize: Resize{
			Cols: cols, Rows: rows,
			XPixel: cols * cellW, YPixel: rows * cellH,
		},
	}
	vx.screenNext.resize(cols, rows)
	vx.screenLast.resize(cols, rows)
	return vx.Window()
}

// FrameSnapshot is an immutable copy of the frame currently staged in Vaxis.
// Its cells and placements are available only through accessors so callers
// cannot change the captured frame.
type FrameSnapshot struct {
	cols       int
	rows       int
	cells      []Cell
	cursor     CursorSnapshot
	placements []PlacementSnapshot
}

// CursorSnapshot is the hardware cursor state captured with a frame.
type CursorSnapshot struct {
	Column  int
	Row     int
	Style   CursorStyle
	Visible bool
}

// PlacementSnapshot describes one graphics placement captured with a frame.
type PlacementSnapshot struct {
	Column  int
	Row     int
	Width   int
	Height  int
	ImageID uint64
	XOffset int
	YOffset int
	ZIndex  int32
	// The part of the image shown, in the image's own pixels. A zero width
	// means all of it.
	SourceX, SourceY, SourceWidth, SourceHeight int
}

// Snapshot returns an immutable copy of the frame currently staged for the
// next render.
func (vx *Vaxis) Snapshot() FrameSnapshot {
	vx.mu.Lock()
	defer vx.mu.Unlock()

	cols, rows := vx.screenNext.size()
	snapshot := FrameSnapshot{
		cols:  cols,
		rows:  rows,
		cells: append([]Cell(nil), vx.screenNext.buf...),
		cursor: CursorSnapshot{
			Column:  vx.cursorNext.col,
			Row:     vx.cursorNext.row,
			Style:   vx.cursorNext.style,
			Visible: vx.cursorNext.visible,
		},
		placements: make([]PlacementSnapshot, 0, len(vx.graphicsNext)),
	}
	for p := range vx.graphicsNext {
		snapshot.placements = append(snapshot.placements, PlacementSnapshot{
			Column:  p.col,
			Row:     p.row,
			Width:   p.w,
			Height:  p.h,
			ImageID: p.id,
			XOffset: p.xOff,
			YOffset: p.yOff,
			SourceX: p.srcX, SourceY: p.srcY,
			SourceWidth: p.srcW, SourceHeight: p.srcH,
			ZIndex: p.z,
		})
	}
	sort.Slice(snapshot.placements, func(i, j int) bool {
		a, b := snapshot.placements[i], snapshot.placements[j]
		if a.Column != b.Column {
			return a.Column < b.Column
		}
		if a.Row != b.Row {
			return a.Row < b.Row
		}
		if a.ImageID != b.ImageID {
			return a.ImageID < b.ImageID
		}
		if a.Width != b.Width {
			return a.Width < b.Width
		}
		if a.Height != b.Height {
			return a.Height < b.Height
		}
		if a.XOffset != b.XOffset {
			return a.XOffset < b.XOffset
		}
		if a.YOffset != b.YOffset {
			return a.YOffset < b.YOffset
		}
		return a.ZIndex < b.ZIndex
	})
	return snapshot
}

// Dimensions returns the captured frame's width and height in cells.
func (s FrameSnapshot) Dimensions() (cols int, rows int) {
	return s.cols, s.rows
}

// Cell returns a captured cell and whether the coordinates are in the frame.
func (s FrameSnapshot) Cell(col int, row int) (Cell, bool) {
	if col < 0 || row < 0 || col >= s.cols || row >= s.rows {
		return Cell{}, false
	}
	return s.cells[row*s.cols+col], true
}

// Cursor returns the captured hardware cursor state.
func (s FrameSnapshot) Cursor() CursorSnapshot {
	return s.cursor
}

// Placements returns a copy of the captured graphics placements.
func (s FrameSnapshot) Placements() []PlacementSnapshot {
	return append([]PlacementSnapshot(nil), s.placements...)
}

// Cell returns the cell staged at col,row, for reading back what a layout drew
// into an offscreen window.
//
// A cell outside the screen is the zero cell rather than a panic. Callers ask
// this about wherever the pointer is, and a pointer position outlives the size
// it was reported in: a resize between the event and the frame is ordinary,
// and taking the application down over it is not.
func (vx *Vaxis) Cell(col int, row int) Cell {
	vx.mu.Lock()
	defer vx.mu.Unlock()
	cols, rows := vx.screenNext.size()
	if col < 0 || row < 0 || col >= cols || row >= rows {
		return Cell{}
	}
	return vx.screenNext.cell(col, row)
}
