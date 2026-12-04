package vaxis

import "testing"

func BenchmarkWindowFill(b *testing.B) {
	win := NewOffscreenWindow(120, 40)
	pane := win.New(0, 0, 34, 40)
	cell := Cell{Character: Character{Grapheme: " ", Width: 1}, Style: Style{Background: IndexColor(4)}}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		pane.Fill(cell)
	}
}

func BenchmarkWindowFillNested(b *testing.B) {
	win := NewOffscreenWindow(120, 40)
	row := win.New(0, 0, 34, 40).New(0, 2, 34, 2)
	cell := Cell{Character: Character{Grapheme: " ", Width: 1}, Style: Style{Background: IndexColor(4)}}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		row.Fill(cell)
	}
}

func TestFillStaysInsideEveryAncestor(t *testing.T) {
	win := NewOffscreenWindow(20, 6)
	pane := win.New(2, 1, 6, 3)
	// Asks for more than the pane holds; New clamps it, and Fill must not
	// write a cell past what came back.
	pane.New(1, 1, 99, 99).Fill(Cell{Character: Character{Grapheme: "x", Width: 1}})

	for row := 0; row < 6; row++ {
		for col := 0; col < 20; col++ {
			want := ""
			if col >= 3 && col < 8 && row >= 2 && row < 4 {
				want = "x"
			}
			if got := win.Vx.Cell(col, row).Grapheme; got != want {
				t.Fatalf("cell %d,%d = %q, want %q", col, row, got, want)
			}
		}
	}
}

func TestFillOffScreenWritesNothing(t *testing.T) {
	win := NewOffscreenWindow(10, 4)
	win.New(20, 20, 4, 4).Fill(Cell{Character: Character{Grapheme: "x", Width: 1}})
	for row := 0; row < 4; row++ {
		for col := 0; col < 10; col++ {
			if got := win.Vx.Cell(col, row).Grapheme; got != "" {
				t.Fatalf("cell %d,%d = %q, want empty", col, row, got)
			}
		}
	}
}

func TestPrintTruncateReportsWhatItDrew(t *testing.T) {
	win := NewOffscreenWindow(10, 2)
	if got := win.New(0, 0, 10, 1).PrintTruncate(0, Segment{Text: "abc"}); got != 3 {
		t.Fatalf("advance = %d, want 3", got)
	}
	// A wide grapheme is two columns, not two runes.
	if got := win.New(0, 1, 10, 1).PrintTruncate(0, Segment{Text: "漢字"}); got != 4 {
		t.Fatalf("wide advance = %d, want 4", got)
	}
	// Truncated text fills the window, ellipsis included.
	if got := win.New(0, 0, 4, 1).PrintTruncate(0, Segment{Text: "abcdefgh"}); got != 4 {
		t.Fatalf("truncated advance = %d, want 4", got)
	}
}
