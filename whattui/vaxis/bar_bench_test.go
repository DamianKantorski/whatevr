package vaxis

import (
	"bytes"
	"io"
	"testing"
)

// barCols is a 4k bar at a typical cell width. pawbar renders exactly one row
// of these, which is the shape none of the upstream benchmarks cover.
const barCols = 240

func newBarVaxis(b *testing.B) *Vaxis {
	b.Helper()
	vx := &Vaxis{}
	vx.screenNext = newScreen()
	vx.screenLast = newScreen()
	vx.screenNext.resize(barCols, 1)
	vx.screenLast.resize(barCols, 1)
	vx.caps.rgb = true
	vx.caps.styledUnderlines = true
	vx.caps.unicodeCore = true
	vx.tw = &writer{
		buf:      bytes.NewBuffer(make([]byte, 0, 1<<16)),
		terminal: &terminalWriter{w: io.Discard},
		vx:       vx,
	}
	return vx
}

func barCell(g string, fg Color, bg Color) Cell {
	return Cell{
		Character: Character{Grapheme: g, Width: 1},
		Style:     Style{Foreground: fg, Background: bg},
	}
}

func fillBar(vx *Vaxis, c Cell) {
	for col := 0; col < barCols; col += 1 {
		vx.screenNext.setCellDirect(col, 0, c)
		vx.screenLast.setCellDirect(col, 0, c)
	}
}

// BenchmarkBarRowClean is the common case by a wide margin: the bar redraws,
// nothing changed, and the whole frame is a diff that finds nothing.
func BenchmarkBarRowClean(b *testing.B) {
	vx := newBarVaxis(b)
	fillBar(vx, barCell("a", RGBColor(200, 200, 200), RGBColor(16, 16, 16)))

	vx.refresh = false
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i += 1 {
		vx.render()
		vx.tw.buf.Reset()
	}
}

// BenchmarkBarRowClockTick is a minute rolling over: a handful of cells move.
func BenchmarkBarRowClockTick(b *testing.B) {
	vx := newBarVaxis(b)
	base := barCell("a", RGBColor(200, 200, 200), RGBColor(16, 16, 16))
	fillBar(vx, base)
	alt := barCell("b", RGBColor(200, 200, 200), RGBColor(16, 16, 16))

	vx.refresh = false
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i += 1 {
		c := alt
		if i%2 == 0 {
			c = base
		}
		for col := 100; col < 105; col += 1 {
			vx.screenNext.setCellDirect(col, 0, c)
		}
		vx.render()
		vx.tw.buf.Reset()
	}
}

// BenchmarkBarRowRefresh is a resize or a theme change: every cell is written.
func BenchmarkBarRowRefresh(b *testing.B) {
	vx := newBarVaxis(b)
	for col := 0; col < barCols; col += 1 {
		vx.screenNext.setCellDirect(col, 0, barCell(
			"a",
			RGBColor(uint8(col), 200, 200),
			RGBColor(16, uint8(col), 16),
		))
	}

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i += 1 {
		vx.refresh = true
		vx.render()
		vx.tw.buf.Reset()
	}
}

// BenchmarkBarSetCell* measure the write path, which is paid once per cell per
// frame just like the diff is. Interning the strings into a pointer free
// buffer made the diff twice as fast and this four times slower, which is why
// the screen buffer is still []Cell. See wip/packed-screen-buffer.
func BenchmarkBarSetCellASCII(b *testing.B) {
	vx := newBarVaxis(b)
	c := barCell("a", RGBColor(200, 200, 200), RGBColor(16, 16, 16))

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i += 1 {
		for col := 0; col < barCols; col += 1 {
			vx.screenNext.setCellDirect(col, 0, c)
		}
	}
}

func BenchmarkBarSetCellNerdFont(b *testing.B) {
	vx := newBarVaxis(b)
	// what a bar actually holds: mostly ascii, with an icon every few cells
	icons := []string{"󰄨", "󰍛", "󰔏", "󰕾", "󰤨", "󰂀", "󰃭", "󰥔", "󰖟", "󰝚"}
	cells := make([]Cell, barCols)
	for col := range cells {
		g := "a"
		if col%24 == 0 {
			g = icons[(col/24)%len(icons)]
		}
		cells[col] = barCell(g, RGBColor(200, 200, 200), RGBColor(16, 16, 16))
	}

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i += 1 {
		for col := 0; col < barCols; col += 1 {
			vx.screenNext.setCellDirect(col, 0, cells[col])
		}
	}
}
