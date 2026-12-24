package vt

import (
	"fmt"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func historyLines(s *Screen) []string {
	view := s.History().View()
	lines := make([]string, view.Len())
	for i := range lines {
		lines[i] = strings.TrimRight(rowString(view.Row(i)), " ")
	}
	return lines
}

// The active cursor's row never leaves the screen: blank rows at the bottom go
// first, then rows above the cursor go to history, then rows below it are
// dropped.
func TestResizeKeepsCursorRow(t *testing.T) {
	const five = "one\r\ntwo\r\nthree\r\nfour\r\nfive"

	tests := []struct {
		name          string
		width, height int
		input         string
		toWidth       int
		toHeight      int
		history       []string
		screen        []string
		row, col      int
	}{
		{
			name: "cursor at the top, height only", width: 8, height: 5, input: five + "\x1b[1;2H",
			toWidth: 8, toHeight: 2,
			history: []string{}, screen: []string{"one", "two"}, row: 0, col: 1,
		},
		{
			name: "cursor in the middle, height only", width: 8, height: 5, input: five + "\x1b[3;2H",
			toWidth: 8, toHeight: 2,
			history: []string{"one", "two"}, screen: []string{"three", "four"}, row: 0, col: 1,
		},
		{
			name: "only as many rows leave the top as needed", width: 8, height: 5, input: five + "\x1b[3;2H",
			toWidth: 8, toHeight: 4,
			history: []string{"one"}, screen: []string{"two", "three", "four", "five"}, row: 1, col: 1,
		},
		{
			name: "cursor on the last row, height only", width: 8, height: 5, input: five,
			toWidth: 8, toHeight: 2,
			history: []string{"one", "two", "three"}, screen: []string{"four", "five"}, row: 1, col: 4,
		},
		{
			name: "blank rows at the bottom go first", width: 8, height: 5, input: "one\r\ntwo",
			toWidth: 8, toHeight: 2,
			history: []string{}, screen: []string{"one", "two"}, row: 1, col: 3,
		},
		{
			name: "cursor at the top, width only", width: 8, height: 3, input: "abcdefgh\r\nijklmnop\r\nqrstuvwx\x1b[1;2H",
			toWidth: 4, toHeight: 3,
			history: []string{}, screen: []string{"abcd", "efgh", "ijkl"}, row: 0, col: 1,
		},
		{
			name: "cursor in the middle, width only", width: 8, height: 3, input: "abcdefgh\r\nijklmnop\r\nqrstuvwx\x1b[2;6H",
			toWidth: 4, toHeight: 3,
			history: []string{"abcd", "efgh", "ijkl"}, screen: []string{"mnop", "qrst", "uvwx"}, row: 0, col: 1,
		},
		{
			name: "cursor at the top, width and height", width: 8, height: 3, input: "abcdefgh\r\nijklmnop\r\nqrstuvwx\x1b[H",
			toWidth: 4, toHeight: 1,
			history: []string{}, screen: []string{"abcd"}, row: 0, col: 0,
		},
		{
			name: "cursor in the middle, width and height", width: 8, height: 3, input: "abcdefgh\r\nijklmnop\r\nqrstuvwx\x1b[2;2H",
			toWidth: 4, toHeight: 2,
			history: []string{"abcd", "efgh"}, screen: []string{"ijkl", "mnop"}, row: 0, col: 1,
		},
		{
			name: "cursor on the last row, width and height", width: 8, height: 3, input: "abcdefgh\r\nijklmnop\r\nqrst",
			toWidth: 4, toHeight: 2,
			history: []string{"abcd", "efgh", "ijkl"}, screen: []string{"mnop", "qrst"}, row: 1, col: 4,
		},
		{
			name: "cursor on a wrapped line taller than the screen", width: 20, height: 4,
			input:   "above\r\nabcdefghijklmnopqrst\x1b[2;10H",
			toWidth: 4, toHeight: 2,
			history: []string{"abov", "e", "abcd", "efgh"}, screen: []string{"ijkl", "mnop"}, row: 0, col: 1,
		},
	}

	for _, tt := range tests {
		for _, alternate := range []bool{false, true} {
			name := tt.name
			if alternate {
				name += ", behind the alternate screen"
			}
			t.Run(name, func(t *testing.T) {
				s := NewScreenWithHistory(tt.width, tt.height, HistoryConfig{MaxRows: 100, MaxBytes: 1 << 20})
				s.Write([]byte(tt.input))
				if alternate {
					s.Write([]byte("\x1b[?1049h"))
				}

				s.Resize(tt.toWidth, tt.toHeight)
				if alternate {
					s.Write([]byte("\x1b[?1049l"))
				}

				require.Equal(t, tt.history, historyLines(s), "history")
				require.Equal(t, tt.screen, screenLines(s), "screen")
				requireCursor(t, s, tt.row, tt.col)
			})
		}
	}
}

// A screen without rows or columns is a valid size: a hidden pane can have it.
// It must grow again to a usable screen, on both buffers.
func TestResizeFromACollapsedScreen(t *testing.T) {
	for _, alternate := range []bool{false, true} {
		for _, size := range [][2]int{{8, 0}, {0, 3}, {0, 0}} {
			t.Run(fmt.Sprintf("%dx%d, alternate %t", size[0], size[1], alternate), func(t *testing.T) {
				config := HistoryConfig{MaxRows: 10}
				shrunk := NewScreenWithHistory(8, 3, config)
				shrunk.Write([]byte("one\r\ntwo"))
				created := NewScreenWithHistory(size[0], size[1], config)

				for _, s := range []*Screen{shrunk, created} {
					if alternate {
						s.Write([]byte("\x1b[?1049h"))
					}
					s.Resize(size[0], size[1])
					s.Resize(4, size[1]) // the width alone, then both
					s.Resize(8, 3)
					if alternate {
						s.Write([]byte("\x1b[?1049l"))
					}

					s.Write([]byte("\x1b[2J\x1b[Hagain"))
					require.Equal(t, []string{"again", "", ""}, screenLines(s))
				}
			})
		}
	}
}

// Overwriting can leave a soft row with no text. A cursor on it stands before
// the next character and must not turn the empty columns into spaces.
func TestResizeCursorOnAnEmptySoftRowAddsNoSpace(t *testing.T) {
	s := NewScreenWithHistory(2, 6, HistoryConfig{MaxRows: 100})
	s.Write([]byte("x界y\x1b[1A漢字\x1b[2;2H"))

	s.Resize(8, 6)

	require.Equal(t, "x漢\x00字\x00", screenLines(s)[0])
	requireCursor(t, s, 0, 1)
}

func TestResizeDropsTheSoftLinkToDroppedRows(t *testing.T) {
	tests := []struct {
		name  string
		width int
	}{
		{name: "height only", width: 8},
		{name: "width and height", width: 4},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			s := NewScreenWithHistory(8, 4, HistoryConfig{MaxRows: 100})
			s.Write([]byte("abcdefghijklmnopqrst\x1b[H"))

			s.Resize(tt.width, 2)

			require.False(t, s.LineBounds()[1].Soft, "the continuation is gone")
		})
	}
}

// A shell draws completions below its prompt and repaints them relative to the
// cursor.
func TestResizeProgramRedrawsBelowItsPrompt(t *testing.T) {
	const prompt = "$ git "
	const menu = "\r\nadd-file-to-index\r\nbisect\r\nbranch\r\ncommit"
	const back = "\x1b[4A\r\x1b[6C"

	tests := []struct {
		name          string
		width, height int
	}{
		{name: "height only", width: 30, height: 3},
		{name: "width only", width: 8, height: 6},
		{name: "width and height", width: 8, height: 3},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			s := NewScreenWithHistory(30, 6, HistoryConfig{MaxRows: 100})
			s.Write([]byte(prompt + menu + back))

			s.Resize(tt.width, tt.height)
			requireCursor(t, s, 0, 6)
			s.Write([]byte("\r\x1b[J" + prompt + "c\r\nclean\r\ncommit\x1b[2A\r\x1b[7C"))

			want := make([]string, tt.height)
			copy(want, []string{"$ git c", "clean", "commit"})
			require.Equal(t, want, screenLines(s))
			require.Empty(t, historyLines(s))
			requireCursor(t, s, 0, 7)
		})
	}
}

func TestResizeSavedCursorNeverDecidesWhatIsDropped(t *testing.T) {
	tests := []struct {
		name  string
		input string
	}{
		{name: "saved above the text", input: "\x1b[1;20H\x1b7\x1b[H"},
		{name: "saved past the end of a line", input: "\x1b[2;20H\x1b7\x1b[3;1H"},
		{name: "saved below the text", input: "\x1b[5;20H\x1b7\x1b[H"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			screens := [2]*Screen{}
			for i := range screens {
				s := NewScreenWithHistory(20, 5, HistoryConfig{MaxRows: 100})
				s.Write([]byte("one\r\ntwo\r\nthree\r\nfour"))
				input := tt.input
				if i == 1 {
					input = strings.ReplaceAll(input, "\x1b7", "")
				}
				s.Write([]byte(input))
				s.Resize(5, 3)
				screens[i] = s
			}

			require.Equal(t, historyLines(screens[1]), historyLines(screens[0]))
			require.Equal(t, screenLines(screens[1]), screenLines(screens[0]))
			require.Equal(t, screens[1].LineBounds(), screens[0].LineBounds())
		})
	}
}
