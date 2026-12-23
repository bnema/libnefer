package vt

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func screenLines(s *Screen) []string {
	lines := make([]string, s.Rows())
	for y := range lines {
		lines[y] = strings.TrimRight(lineText(s, y), " ")
	}
	return lines
}

func requireCursor(t *testing.T, s *Screen, row, col int) {
	t.Helper()
	require.Equal(t, [2]int{row, col}, [2]int{s.Row, s.Col}, "cursor (row, col)")
}

func TestResizeWrapsHardLines(t *testing.T) {
	const line = "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKL" // 38 columns
	history := HistoryConfig{MaxRows: 100, MaxBytes: 1 << 20}

	tests := []struct {
		name          string
		width, height int
		input         string
		run           func(t *testing.T, s *Screen)
	}{
		{
			name: "shrink wraps and growth joins", width: 50, height: 6, input: line + "\r\n",
			run: func(t *testing.T, s *Screen) {
				s.Resize(25, 6)
				require.Equal(t, []string{line[:25], line[25:], "", "", "", ""}, screenLines(s))
				require.Equal(t, []LineBound{{End: 25, Soft: true}, {End: 13}}, s.LineBounds()[:2])
				requireCursor(t, s, 2, 0)

				s.Resize(50, 6)
				require.Equal(t, []string{line, "", "", "", "", ""}, screenLines(s))
				require.Equal(t, LineBound{End: 38}, s.LineBounds()[0])
				requireCursor(t, s, 1, 0)
			},
		},
		{
			name: "cursors follow their characters over several rows", width: 50, height: 6,
			input: line + "\x1b[1;31H\x1b7\x1b[1;13H",
			run: func(t *testing.T, s *Screen) {
				s.Resize(10, 6)
				require.Equal(t, []string{line[:10], line[10:20], line[20:30], line[30:], "", ""}, screenLines(s))
				requireCursor(t, s, 1, 2)
				s.Write([]byte("\x1b8"))
				requireCursor(t, s, 3, 0)
			},
		},
		{
			name: "erased and printed trailing blanks add no rows", width: 40, height: 4,
			input: "one\x1b[K\r\ntwo" + strings.Repeat(" ", 30) + "\r\nend",
			run: func(t *testing.T, s *Screen) {
				s.Resize(10, 4)
				require.Equal(t, []string{"one", "two", "end", ""}, screenLines(s))
				require.False(t, s.LineBounds()[0].Soft)
				require.False(t, s.LineBounds()[1].Soft)
			},
		},
		{
			name: "coloured blanks reach the new edge and add no rows", width: 20, height: 4,
			input: "abcdefghijkl\x1b[41m\x1b[K\x1b[m\r\nxy\x1b[42m    \x1b[m\r\n",
			run: func(t *testing.T, s *Screen) {
				red := s.Cell(19, 0).Style
				s.Resize(8, 4)
				require.Equal(t, []string{"abcdefgh", "ijkl", "xy", ""}, screenLines(s))
				require.Equal(t, red, s.Cell(7, 1).Style)
				require.Equal(t, 2, s.Cell(5, 2).Style.Background)
			},
		},
		{
			name: "prompt cursor after a trailing space stays after it", width: 20, height: 4,
			input: "abc$ ",
			run: func(t *testing.T, s *Screen) {
				s.Resize(4, 4)
				requireCursor(t, s, 1, 1)
				s.Write([]byte("x"))
				require.Equal(t, []string{"abc$", " x", "", ""}, screenLines(s))
				s.Resize(20, 4)
				require.Equal(t, "abc$ x", screenLines(s)[0])
				requireCursor(t, s, 0, 6)
			},
		},
		{
			name: "cursor at the end of a full row keeps the pending wrap", width: 20, height: 4,
			input: "prompt$>",
			run: func(t *testing.T, s *Screen) {
				s.Resize(8, 4)
				requireCursor(t, s, 0, 8)
				s.Resize(8, 3)
				requireCursor(t, s, 0, 8)
				s.Write([]byte("x"))
				require.Equal(t, []string{"prompt$>", "x", ""}, screenLines(s))
				require.True(t, s.LineBounds()[0].Soft)
			},
		},
		{
			name: "without autowrap the cursor stays on the last column", width: 20, height: 4,
			input: "\x1b[?7lprompt$>",
			run: func(t *testing.T, s *Screen) {
				s.Resize(8, 4)
				requireCursor(t, s, 0, 7)
			},
		},
		{
			name: "wide character at the new edge moves to the next row", width: 12, height: 4,
			input: "abc界def\r\n",
			run: func(t *testing.T, s *Screen) {
				s.Resize(4, 4)
				assertNoOrphanWideCells(t, s)
				require.Equal(t, LineBound{End: 3, Soft: true}, s.LineBounds()[0])
				assertCell(t, s, 0, 1, '界')
				assertContinuation(t, s, 1, 1)
				s.Resize(12, 4)
				assertCell(t, s, 3, 0, '界')
				assertCell(t, s, 5, 0, 'd')
			},
		},
		{
			name: "text shifted past the line extent is kept", width: 10, height: 4,
			input: "abc\x1b[1;1H\x1b[5@",
			run: func(t *testing.T, s *Screen) {
				s.Resize(6, 4)
				require.Equal(t, []string{"     a", "bc", "", ""}, screenLines(s))
			},
		},
		{
			name: "rows leaving the top keep bounds and identity", width: 10, height: 3,
			input: "0123456789\r\nabcdefghij\r\n",
			run: func(t *testing.T, s *Screen) {
				ids := s.RowIDs()
				s.Resize(4, 3)
				require.Equal(t, []string{"efgh", "ij", ""}, screenLines(s))
				view := s.History().View()
				require.Equal(t, 4, view.Len())
				for i, want := range []struct {
					text  string
					bound LineBound
				}{
					{"0123", LineBound{End: 4, Soft: true}},
					{"4567", LineBound{End: 4, Soft: true}},
					{"89  ", LineBound{End: 2}},
					{"abcd", LineBound{End: 4, Soft: true}},
				} {
					require.Equal(t, want.text, rowString(view.Row(i)), "history row %d", i)
					require.Equal(t, want.bound, view.Bound(i), "history bound %d", i)
				}
				require.Equal(t, ids[0], view.RowID(0))
				require.Equal(t, ids[1], view.RowID(3))
				require.NotContains(t, s.RowIDs(), ids[0])
				require.Equal(t, ids[2], s.RowID(2))
			},
		},
		{
			name: "text below the cursor goes to history when wrapping pushes it out", width: 8, height: 3,
			input: "abcdefgh\r\nijklmnop\r\nqrstuvwx\x1b[H",
			run: func(t *testing.T, s *Screen) {
				s.Resize(4, 3)
				require.Equal(t, []string{"mnop", "qrst", "uvwx"}, screenLines(s))
				require.Equal(t, 3, s.History().Len())
				requireCursor(t, s, 0, 0)
			},
		},
		{
			name: "text below the cursor goes to history when the height shrinks", width: 8, height: 3,
			input: "one\r\ntwo\r\nthree\x1b[H",
			run: func(t *testing.T, s *Screen) {
				s.Resize(8, 1)
				require.Equal(t, []string{"three"}, screenLines(s))
				require.Equal(t, 2, s.History().Len())
			},
		},
		{
			name: "blank remainder of a line in history keeps the cursor after it", width: 8, height: 2,
			input: "ab          \r\n\x1b[H\x1b[4C",
			run: func(t *testing.T, s *Screen) {
				require.Equal(t, 1, s.History().Len())
				s.Resize(2, 2)
				s.Write([]byte("z"))
				require.Equal(t, []string{"ab          z"}, logicalLines(t, s))
			},
		},
		{
			name: "cursor on a coloured blank row keeps its column", width: 12, height: 3,
			input: "0123456789\r\n\x1b[41m\x1b[K\x1b[5@\x1b[m\x1b[3C",
			run: func(t *testing.T, s *Screen) {
				s.Write([]byte("\x1b[41m\x1b[1K\x1b[m"))
				s.Resize(6, 3)
				requireCursor(t, s, 2, 3)
			},
		},
		{
			name: "cursor after a written row survives rows leaving the top", width: 12, height: 4,
			input: "a\r\nb\r\n\r\nabcdef  ",
			run: func(t *testing.T, s *Screen) {
				s.Resize(8, 2)
				requireCursor(t, s, 1, 8)
				s.Write([]byte("x"))
				require.Equal(t, []string{"abcdef", "x"}, screenLines(s))
			},
		},
		{
			name: "primary pending wrap survives autowrap disabled on the alternate screen", width: 20, height: 4,
			input: "prompt$>\x1b[?1049h\x1b[?7l",
			run: func(t *testing.T, s *Screen) {
				s.Resize(8, 4)
				s.Write([]byte("\x1b[?7h\x1b[?1049lx"))
				require.Equal(t, []string{"prompt$>", "x", "", ""}, screenLines(s))
			},
		},
		{
			name: "saved primary reflows under the alternate screen", width: 20, height: 4,
			input: "abcdefghijkl$ \x1b[?1049h0123456789ABCDEFGHIJKLMN",
			run: func(t *testing.T, s *Screen) {
				s.Resize(8, 4)
				require.Equal(t, []string{"01234567", "KLMN", "", ""}, screenLines(s), "alternate is copied and clamped")
				s.Write([]byte("\x1b[?1049l"))
				require.Equal(t, []string{"abcdefgh", "ijkl$", "", ""}, screenLines(s))
				requireCursor(t, s, 1, 6)
			},
		},
		{
			name: "primary cursor keeps its pending wrap under the alternate screen", width: 20, height: 4,
			input: "prompt$>\x1b[?1049h",
			run: func(t *testing.T, s *Screen) {
				s.Resize(8, 4)
				s.Write([]byte("\x1b[?1049lx"))
				require.Equal(t, []string{"prompt$>", "x", "", ""}, screenLines(s))
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			s := NewScreenWithHistory(tt.width, tt.height, history)
			s.Write([]byte(tt.input))
			tt.run(t, s)
		})
	}
}
