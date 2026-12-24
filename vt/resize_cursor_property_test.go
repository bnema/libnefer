package vt

import (
	"fmt"
	"math/rand/v2"
	"strings"
	"testing"

	renderer "bnema.dev/libnefer/vt/core"
	"github.com/stretchr/testify/require"
)

// printed returns the characters of history then screen, blanks left out, and
// the number of them held by history.
func printed(s *Screen) (text []rune, history int) {
	add := func(row []renderer.Cell) {
		for _, cell := range row {
			if !cell.Continuation && cell.Rune != ' ' {
				text = append(text, cell.Rune)
			}
		}
	}
	view := s.History().View()
	for i := range view.Len() {
		add(view.Row(i))
	}
	history = len(text)
	for y := range s.Rows() {
		add(s.RowCells(y))
	}
	return text, history
}

type cursorSpot struct {
	before int // characters preceding the cursor, history included
	under  renderer.Cell
}

func spotAt(s *Screen, row, col int) cursorSpot {
	_, history := printed(s)
	spot := cursorSpot{before: history, under: renderer.Cell{Rune: ' '}}
	// A soft row may end in padding, left by a wide character that did not fit.
	// A position there is the position of the first cell of the next row.
	bounds := s.LineBounds()
	for bounds[row].Soft && col >= bounds[row].End && row+1 < s.Rows() && defaultBlankFrom(s.RowCells(row), col) {
		row, col = row+1, 0
	}
	for y := range row + 1 {
		cells := s.RowCells(y)
		if y == row {
			if col < len(cells) {
				// The right half of a wide character stands for that character.
				spot.under.Continuation = cells[col].Continuation
				if cells[col].Continuation {
					col--
				}
				spot.under.Rune = cells[col].Rune
			}
			cells = cells[:min(col, len(cells))]
		}
		for _, cell := range cells {
			if !cell.Continuation && cell.Rune != ' ' {
				spot.before++
			}
		}
	}
	return spot
}

func defaultBlankFrom(row []renderer.Cell, col int) bool {
	for _, cell := range row[min(col, len(row)):] {
		if !cell.Equal(renderer.BlankCell()) {
			return false
		}
	}
	return true
}

// checkResizeKeepsCursor turns ops into output that moves the cursor anywhere,
// and resizes. A second screen never saves the cursor: a saved cursor must not
// change what a resize keeps.
func checkResizeKeepsCursor(t *testing.T, ops []byte) {
	t.Helper()
	words := []string{"a", "word", "0123456789", "界", "漢字かな", "x界y", "long-" + strings.Repeat("=", 37), "  ", "\r\n", "\r\n", "\x1b[K", "\x1b[J", "\x1b[41m", "\x1b[m"}
	config := HistoryConfig{MaxRows: 1 << 20, MaxBytes: 1 << 30}
	s, plain := NewScreenWithHistory(20, 5, config), NewScreenWithHistory(20, 5, config)
	var trace strings.Builder
	write := func(text string) {
		trace.WriteString(text)
		s.Write([]byte(text))
		plain.Write([]byte(text))
	}
	for i := 0; i+1 < len(ops); i += 2 {
		op, arg := int(ops[i]%10), int(ops[i+1])
		switch op {
		case 0, 1, 2, 3:
			write(words[arg%len(words)])
		case 4:
			write(fmt.Sprintf("\x1b[%d;%dH", 1+arg%11, 1+(arg+int(ops[i]))%53))
		case 5:
			write(fmt.Sprintf("\x1b[%d%c", 1+arg%5, "ABCD"[arg%4]))
		case 6:
			trace.WriteString("<save>")
			s.Write([]byte("\x1b7"))
		default:
			width, height := 2+arg%48, 1+(arg/48+int(ops[i]/10))%10
			before, _ := printed(s)
			spot := spotAt(s, s.Row, s.Col)
			onText := s.Col < s.Columns() && s.RowCells(s.Row)[s.Col].Rune != ' '
			saved, savedSpot := s.savedCursor.saved, cursorSpot{}
			if row, col := s.savedCursor.row, s.savedCursor.col; saved && row < s.Rows() && col < s.Columns() && s.RowCells(row)[col].Rune != ' ' {
				// Only a saved cursor on a character has one to follow.
				savedSpot = spotAt(s, row, col)
			}

			s.Resize(width, height)
			plain.Resize(width, height)
			fmt.Fprintf(&trace, "<%dx%d>", width, height)
			context := fmt.Sprintf("output %q", trace.String())

			assertNoOrphanWideCells(t, s)
			after, history := printed(s)
			got := spotAt(s, s.Row, s.Col)
			// A cursor that was not on a character, but before one on a later row,
			// has nothing under it once that row is dropped.
			if !onText && got.before == len(after) && len(after) < len(before) || !onText && s.Col == s.Columns() && s.Row == s.Rows()-1 {
				got.under = spot.under
			}
			require.Equal(t, spot, got, "active cursor, %s", context)
			require.LessOrEqual(t, len(after), len(before), context)
			require.Equal(t, string(before[:len(after)]), string(after), "text may only go from the end, %s", context)
			if len(after) < len(before) {
				require.Zero(t, s.Row, "text dropped while rows remain above the cursor, %s", context)
			}

			want, wantHistory := printed(plain)
			require.Equal(t, string(want), string(after), "saved cursor changed the text, %s", context)
			require.Equal(t, wantHistory, history, "saved cursor changed history, %s", context)
			require.Equal(t, [2]int{plain.Row, plain.Col}, [2]int{s.Row, s.Col}, context)

			// The saved cursor follows its character while it is on screen.
			if savedSpot.under.Rune != 0 && savedSpot.before >= history && savedSpot.before < len(after) {
				require.Equal(t, savedSpot, spotAt(s, s.savedCursor.row, s.savedCursor.col), "saved cursor, %s", context)
			}
		}
	}
}

func TestResizeKeepsCursorCharacter(t *testing.T) {
	for seed := range uint64(3000) {
		r := rand.New(rand.NewPCG(seed, 0xc0250))
		ops := make([]byte, 2+2*r.IntN(80))
		for i := range ops {
			ops[i] = byte(r.IntN(256))
		}
		checkResizeKeepsCursor(t, ops)
		if t.Failed() {
			t.Fatalf("seed %d", seed)
		}
	}
}

func FuzzResizeKeepsCursorCharacter(f *testing.F) {
	f.Add([]byte{0, 2, 0, 8, 0, 2, 4, 0, 7, 3})
	f.Add([]byte{0, 6, 6, 0, 4, 12, 9, 200, 7, 46})
	f.Add([]byte("002Y7x2X\"701")) // soft rows without text above the cursor
	f.Fuzz(func(t *testing.T, ops []byte) {
		if len(ops) > 300 {
			t.Skip("long inputs add no new states")
		}
		checkResizeKeepsCursor(t, ops)
	})
}
