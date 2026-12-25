package render

import (
	"testing"

	"bnema.dev/libnefer/gui/internal/layout"
)

// A cursor stays in its cells however low they are, and no pixel of it is
// painted twice.
func TestCellCursorInLowCells(t *testing.T) {
	f := cellFont(t)
	for _, size := range []float64{8, 28, 60} {
		for line := 1.0; line <= 12; line++ {
			for _, shape := range []layout.CellCursorShape{layout.CellCursorBar, layout.CellCursorUnderline, layout.CellCursorOutline} {
				for _, scale := range []float64{1, 2} {
					p, err := NewPreparer(1024, 4)
					if err != nil {
						t.Fatal(err)
					}
					g := &layout.CellGrid{Cols: 2, Rows: 3, Cells: make([]layout.Cell, 6), Cursor: layout.CellCursor{Row: 1, Width: 2, Shape: shape, Color: cellRed}}
					cmd := cellCommand(f, g)
					cmd[0].Rect.X, cmd[0].Rect.Y = 0, 0
					cmd[0].Cells.Size, cmd[0].Cells.LineHeight, cmd[0].Cells.SetLineHeight = size, line, true
					m := cmd[0].Cells.Metrics(scale)
					frame, err := p.Prepare(cmd, scale, 8000, 8000)
					if err != nil {
						t.Fatal(err)
					}
					painted := map[[2]int]int{}
					for _, q := range frame.Quads {
						for y := int(q.Rect.Y); y < int(q.Rect.Y+q.Rect.H); y++ {
							for x := int(q.Rect.X); x < int(q.Rect.X+q.Rect.W); x++ {
								painted[[2]int{x, y}]++
							}
						}
					}
					if len(painted) == 0 {
						t.Errorf("size %v, line height %v, shape %v: no cursor", size, line, shape)
					}
					for at, n := range painted {
						if n != 1 || at[1] < m.Height || at[1] >= 2*m.Height || at[0] < 0 || at[0] >= 2*m.Width {
							t.Fatalf("size %v, line height %v, scale %v, shape %v: pixel %v painted %d times, cells of %+v", size, line, scale, shape, at, n, m)
						}
					}
				}
			}
		}
	}
}
