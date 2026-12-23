package vt

import (
	"fmt"
	"testing"

	renderer "bnema.dev/libnefer/vt/core"
)

var benchmarkSealViewSink HistoryView

// benchmarkSealRow builds a styled 182-column line like sustained build or log
// output: a colored prefix, plain text, then blank padding.
func benchmarkSealRow(width, n int) []renderer.Cell {
	row := make([]renderer.Cell, width)
	text := fmt.Sprintf("line %08d the quick brown fox jumps over the lazy dog", n)
	for i := range row {
		row[i].Rune = ' '
		row[i].Style = renderer.DefaultStyle()
	}
	for i, r := range text {
		if i >= width {
			break
		}
		row[i].Rune = r
		if i < 13 {
			row[i].Style = renderer.Style{Foreground: n%7 + 1, Bold: true}
			row[i].Style.Background = -1
		}
	}
	return row
}

// BenchmarkHistorySealAndTailView measures the append → seal path under
// sustained output with a full, evicting scrollback, plus the tail-view capture
// a consumer performs between seals. One op is one appended row.
func BenchmarkHistorySealAndTailView(b *testing.B) {
	const width = 182
	for _, mode := range []string{"seal-only", "view-each-row", "seal-and-view"} {
		b.Run(mode, func(b *testing.B) {
			h := NewHistory(HistoryConfig{MaxRows: 10_000, MaxBytes: 1 << 30, ChunkRows: 64})
			rows := make([][]renderer.Cell, 256)
			for i := range rows {
				rows[i] = benchmarkSealRow(width, i)
			}
			for i := range 10_000 + 64 {
				if err := h.Append(rows[i%len(rows)], LineBound{End: 60}); err != nil {
					b.Fatal(err)
				}
			}
			b.ReportAllocs()
			i := 0
			for b.Loop() {
				if err := h.Append(rows[i%len(rows)], LineBound{End: 60}); err != nil {
					b.Fatal(err)
				}
				i++
				switch mode {
				case "view-each-row":
					benchmarkSealViewSink = h.View()
				case "seal-and-view":
					if i%16 == 0 {
						benchmarkSealViewSink = h.SealAndView()
					}
				}
			}
		})
	}
}
