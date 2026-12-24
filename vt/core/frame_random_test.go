package core

import (
	"fmt"
	"math/rand"
	"testing"

	"github.com/stretchr/testify/require"
)

// requireExactReferences checks the counts of styles and payloads against the
// cells that use them, and that every other slot is free.
func requireExactReferences(t *testing.T, f Frame, msg string) {
	t.Helper()
	require.NoError(t, f.CheckInvariants(), msg)
	for id, slot := range f.page.styles {
		require.False(t, id != 0 && slot.used && slot.refs == 0, "%s: style %d is leaked", msg, id)
	}
}

// Random writes leave the cells of a plain grid and exact reference counts.
func TestFrameRandomWritesKeepExactReferences(t *testing.T) {
	var payloads []CellPayload
	for i := range 3 {
		p, err := NewCellPayload("", fmt.Sprintf("https://example.test/%d", i))
		require.NoError(t, err)
		payloads = append(payloads, p)
	}
	for seed := range int64(12) {
		r := rand.New(rand.NewSource(seed))
		width, height := 1+r.Intn(20), 1+r.Intn(5)
		f := NewFrame(width, height)
		grid := make([][]Cell, height)
		for y := range grid {
			grid[y] = f.Row(y)
		}
		style := func() Style {
			s := Style{Foreground: r.Intn(6), Background: -1}
			if r.Intn(4) == 0 {
				return DefaultStyle()
			}
			if r.Intn(4) == 0 {
				s.ForegroundRGB = RGB{R: uint8(r.Intn(3))} // not part of the canonical style
			}
			return s
		}
		cell := func() Cell {
			c := Cell{Rune: rune('a' + r.Intn(26)), Style: style()}
			switch r.Intn(8) {
			case 0:
				c.Payload = payloads[r.Intn(len(payloads))]
			case 1:
				c.Rune, c.Continuation = 0, true
			}
			return c
		}
		canonical := func(c Cell) Cell { c.Style = c.Style.Canonical(); return c }
		for step := range 300 {
			x, y := r.Intn(width), r.Intn(height)
			op := r.Intn(8)
			switch op {
			case 0:
				c := cell()
				f.Set(x, y, c)
				grid[y][x] = canonical(c)
			case 1, 2: // runs of one style, repaints and plain cells
				row := make([]Cell, 1+r.Intn(width+2))
				for i := range row {
					row[i] = cell()
					if i > 0 && r.Intn(3) != 0 {
						row[i].Style = row[i-1].Style
					}
					if x+i < width && r.Intn(4) == 0 {
						row[i] = grid[y][x+i]
					}
				}
				n := f.WriteRow(y, x, row)
				require.Equal(t, min(len(row), width-x), n)
				for i := range n {
					grid[y][x+i] = canonical(row[i])
				}
			case 3:
				text := []byte("the quick brown fox")[:r.Intn(20)]
				s := style()
				want := 0
				for want < min(len(text), width-x) && !grid[y][x+want].Continuation && (x+want+1 == width || !grid[y][x+want+1].Continuation) {
					want++
				}
				require.Equal(t, want, f.WriteASCII(x, y, text, s), "seed %d step %d", seed, step)
				for i := range want {
					grid[y][x+i] = Cell{Rune: rune(text[i]), Style: s.Canonical()}
				}
			case 4:
				src := r.Intn(width)
				count := r.Intn(width - max(x, src) + 1)
				f.CopyRow(y, x, src, count)
				copy(grid[y][x:x+count], append([]Cell(nil), grid[y][src:src+count]...))
			case 5:
				c := cell()
				f.FillRow(y, x, width, c)
				for i := x; i < width; i++ {
					grid[y][i] = canonical(c)
				}
			case 6:
				n := 1
				if r.Intn(4) == 0 {
					n = height // a blank frame
				}
				f.ScrollUp(0, height-1, n)
				grid = grid[n:]
				for range n {
					grid = append(grid, NewFrame(width, 1).Row(0))
				}
			case 7:
				if r.Intn(8) != 0 {
					continue
				}
				f.Reset()
				for y := range grid {
					grid[y] = NewFrame(width, 1).Row(0)
				}
				require.Equal(t, NewFrame(width, height).LogicalBytes(), f.LogicalBytes(), "seed %d step %d", seed, step)
			}
			msg := fmt.Sprintf("seed %d step %d operation %d", seed, step, op)
			requireExactReferences(t, f, msg)
			payload := false
			for y := range grid {
				require.Equal(t, grid[y], f.Row(y), msg)
				for x, c := range grid[y] {
					require.Equal(t, c, f.Cell(x, y), msg)
					payload = payload || !c.Payload.Empty()
				}
			}
			require.Equal(t, payload, f.HasPayloads(), msg)
		}
		f.ScrollUp(0, height-1, height)
		requireExactReferences(t, f, "blank")
		require.Equal(t, NewFrame(width, height).LogicalBytes(), f.LogicalBytes(), "nothing outlives its cells")
	}
}

func TestWriteASCIIPanicsOutsideTheFrame(t *testing.T) {
	f := NewFrame(3, 2)
	for _, at := range [][2]int{{3, 0}, {-1, 0}, {0, 2}, {0, -1}} {
		require.Panics(t, func() { f.WriteASCII(at[0], at[1], []byte("a"), DefaultStyle()) }, "%v", at)
	}
}

func TestWriteASCIIDoesNotAllocate(t *testing.T) {
	f := NewFrame(80, 1)
	text := []byte("the quick brown fox jumps over the lazy dog")
	style := Style{Bold: true}
	require.Zero(t, testing.AllocsPerRun(20, func() { f.WriteASCII(0, 0, text, style) }))
}

func TestAppendRowKeepsWhatPrecedesIt(t *testing.T) {
	f := NewFrame(2, 2)
	f.Set(1, 1, Cell{Rune: 'b', Style: Style{Bold: true}})
	first := Cell{Rune: 'a', Style: DefaultStyle()}
	require.Equal(t, []Cell{first, f.Cell(0, 1), f.Cell(1, 1)}, f.AppendRow([]Cell{first}, 1))
	require.Equal(t, []Cell{first}, NewFrame(0, 1).AppendRow([]Cell{first}, 0))
	require.Panics(t, func() { f.AppendRow(nil, 2) })
}
