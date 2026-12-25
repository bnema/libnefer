package vt

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	renderer "bnema.dev/libnefer/vt/core"
	"github.com/stretchr/testify/require"
)

type savedScreen struct {
	sealed           [][]byte
	tail, transcript []byte
}

// saveScreen saves s as a program keeping it across a reboot would.
func saveScreen(t testing.TB, s *Screen) savedScreen {
	t.Helper()
	var saved savedScreen
	view := s.History().SnapshotView()
	for i := range view.ChunkCount() {
		blob, err := MarshalHistoryChunk(view.Chunk(i))
		require.NoError(t, err)
		saved.sealed = append(saved.sealed, blob)
	}
	var err error
	saved.tail, err = MarshalHistoryTail(view)
	require.NoError(t, err)
	saved.transcript, err = s.RecoveryTranscriptSnapshot().Marshal()
	require.NoError(t, err)
	return saved
}

func (saved savedScreen) restore(t testing.TB, width, height int, config HistoryConfig) *Screen {
	t.Helper()
	s, err := NewScreenWithRestoredView(width, height, config, saved.sealed, saved.tail, saved.transcript)
	require.NoError(t, err)
	return s
}

// restoredText lists the history rows and the view rows of s, a soft row ending
// in "+".
func restoredText(s *Screen) (history, view []string) {
	text := func(cells []renderer.Cell, bound LineBound) string {
		var b strings.Builder
		for _, c := range cells {
			if !c.Continuation {
				b.WriteRune(c.Rune)
			}
		}
		out := strings.TrimRight(b.String(), " ")
		if bound.Soft {
			out += "+"
		}
		return out
	}
	h := s.History().View()
	for y := range h.Len() {
		history = append(history, text(h.Row(y), h.Bound(y)))
	}
	for y := range s.Rows() {
		view = append(view, text(s.RowCells(y), s.LineBounds()[y]))
	}
	return history, view
}

// requireDistinctRowIDs checks that no ID repeats and that s will not give one
// of them again.
func requireDistinctRowIDs(t testing.TB, s *Screen) {
	t.Helper()
	seen := make(map[RowID]bool)
	ids := s.RowIDs()
	h := s.History().View()
	for y := range h.Len() {
		ids = append(ids, h.RowID(y))
	}
	for _, id := range ids {
		require.NotZero(t, id)
		require.False(t, seen[id], "row ID %d repeats", id)
		require.LessOrEqual(t, id, s.nextRowID)
		seen[id] = true
	}
}

func TestNewScreenWithRestoredView(t *testing.T) {
	large := HistoryConfig{MaxRows: 100, ChunkRows: 4}
	const (
		two  = "one\r\ntwo"
		edge = "abcdefghijKLMNOPQRSTuv\r\nx\r\ny\r\nz" // wraps across history and screen
	)
	tests := []struct {
		name          string
		output        string
		width, height int // of the saved screen
		newW, newH    int
		config        HistoryConfig
		history, view []string
		row           int
	}{
		{"same size", two, 10, 4, 10, 4, large, nil, []string{"one", "two", "", ""}, 2},
		{"wider", two, 10, 4, 20, 4, large, nil, []string{"one", "two", "", ""}, 2},
		{"narrower", two, 10, 4, 2, 4, large, []string{"on+"}, []string{"e", "tw+", "o", ""}, 3},
		{"shorter", two, 10, 4, 10, 2, large, []string{"one"}, []string{"two", ""}, 1},
		{"taller", two, 10, 4, 10, 6, large, nil, []string{"one", "two", "", "", "", ""}, 2},
		{"one row", two, 10, 4, 10, 1, large, []string{"one", "two"}, []string{""}, 0},
		{"wrap across the edge", edge, 10, 4, 10, 4, large, []string{"abcdefghij+", "KLMNOPQRST+", "uv"}, []string{"x", "y", "z", ""}, 3},
		{"wrap across the edge, taller", edge, 10, 4, 10, 8, large, []string{"abcdefghij+", "KLMNOPQRST+"}, []string{"uv", "x", "y", "z", "", "", "", ""}, 4},
		{"wrap across the edge, narrower", edge, 10, 4, 5, 5, large, []string{"abcdefghij+", "KLMNOPQRST+"}, []string{"uv", "x", "y", "z", ""}, 4},
		{"screen lines join", "abcdefghijklm\r\nz", 10, 4, 20, 4, large, nil, []string{"abcdefghijklm", "z", "", ""}, 2},
		{"wide cell at the edge", "abcd界e", 6, 3, 5, 4, large, nil, []string{"abcd+", "界e", "", ""}, 2},
		{"wide cell ending the row", "abc界\r\nd", 5, 3, 5, 3, large, nil, []string{"abc界", "d", ""}, 2},
		{"empty screen", "", 10, 3, 10, 3, large, nil, []string{"", "", ""}, 0},
		{"blank screen over history", "a\r\n\r\n\r\n\r\n", 10, 3, 10, 3, large, []string{"a", ""}, []string{"", "", ""}, 0},
		{"full screen", "1\r\n2\r\n3\r\n4", 10, 4, 10, 4, large, []string{"1"}, []string{"2", "3", "4", ""}, 3},
		{"coloured blank rows at the end", "1\r\n2\r\n\x1b[44m    \r\n    ", 10, 4, 10, 3, large, nil, []string{"1", "2", ""}, 2},
		{"blank rows inside", "1\r\n\r\n3", 10, 4, 10, 4, large, nil, []string{"1", "", "3", ""}, 3},
		{"alternate screen", "$ vim\x1b[?1049h\x1b[Hfile\x1b[3;1HINSERT", 10, 4, 10, 4, large,
			[]string{"$ vim"}, []string{"file", "", "INSERT", ""}, 3},
		{"fewer history rows", "1\r\n2\r\n3\r\n4\r\n5\r\n6\r\n7", 10, 4, 10, 3, HistoryConfig{MaxRows: 2}, []string{"4", "5"}, []string{"6", "7", ""}, 2},
		{"no history", "1\r\n2\r\n3\r\n4\r\n5", 10, 4, 10, 3, HistoryConfig{}, nil, []string{"4", "5", ""}, 2},
		{"no rows", two, 10, 4, 10, 0, large, []string{"one", "two"}, nil, 0},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			s := NewScreenWithHistory(tt.width, tt.height, large)
			s.Write([]byte(tt.output))
			restored := saveScreen(t, s).restore(t, tt.newW, tt.newH, tt.config)

			history, view := restoredText(restored)
			require.Equal(t, tt.history, history)
			require.Equal(t, tt.view, view)
			require.Equal(t, [2]int{tt.row, 0}, [2]int{restored.Row, restored.Col})
			requireDistinctRowIDs(t, restored)
			requireIncreasingRowIDs(t, restored, 0)
			require.Equal(t, []renderer.Damage{renderer.FullRedraw()}, restored.Damage())
			if tt.newH == 0 {
				return
			}

			// The new program writes below, and the screen still resizes.
			restored.Write([]byte("new\r\n$ \r\n\n\n\n\n\n\nend"))
			requireDistinctRowIDs(t, restored)
			restored.Resize(7, 5)
			requireDistinctRowIDs(t, restored)
		})
	}
}

// TestNewScreenWithRestoredViewKeepsCellsAndNothingElse: cells and row IDs come
// back, and no state of the former program does.
func TestNewScreenWithRestoredViewKeepsCellsAndNothingElse(t *testing.T) {
	config := HistoryConfig{MaxRows: 10}
	s := NewScreenWithHistory(10, 4, config)
	s.Write([]byte("\x1b[1;3;4;38;2;1;2;3;48;5;9mred界\x1b[m \x1b[7mx\r\n\x1b[31;42mtail\x1b[K"))
	s.Write([]byte("\x1b[?6h\x1b[2;3r\x1b[4h\x1b[?7l\x1b(0\x1b[?25l\x1b[5 q\x1b[?1h\x1b[?2004h\x1b[?1000h\x1b[>1u\x1b]0;t\x07\x1b7\x1b[3"))
	restored := saveScreen(t, s).restore(t, 10, 4, config)

	for y := range 2 {
		require.Equal(t, s.RowCells(y), restored.RowCells(y))
		require.Equal(t, s.LineBounds()[y], restored.LineBounds()[y])
		require.Equal(t, s.RowID(y), restored.RowID(y))
	}
	fresh := NewScreenWithHistory(10, 4, config)
	for _, screen := range []*Screen{restored, fresh} {
		screen.buffer, screen.frame, screen.history = nil, renderer.Frame{}, nil
		screen.Row, screen.nextRowID = 0, 0
	}
	require.Equal(t, fresh, restored)
}

func TestNewScreenWithRestoredViewRejectsBadData(t *testing.T) {
	config := HistoryConfig{MaxRows: 10}
	s := NewScreenWithHistory(10, 3, config)
	s.Write([]byte("s3cret\r\nb\r\nc\r\nd\r\ne"))
	good := saveScreen(t, s)
	damaged := func(b []byte) []byte { return b[:len(b)-1] }
	tests := []struct {
		name   string
		config HistoryConfig
		change func(*savedScreen)
	}{
		{"config", HistoryConfig{MaxRows: -1}, func(*savedScreen) {}},
		{"sealed", config, func(v *savedScreen) { v.sealed = [][]byte{damaged(v.tail)} }},
		{"tail", config, func(v *savedScreen) { v.tail = damaged(v.tail) }},
		{"transcript", config, func(v *savedScreen) { v.transcript = damaged(v.transcript) }},
		{"no transcript", config, func(v *savedScreen) { v.transcript = nil }},
		{"repeated row IDs", config, func(v *savedScreen) { v.tail = v.transcript }},
		{"rows over the byte limit", HistoryConfig{MaxBytes: 100}, func(*savedScreen) {}},
		{"only transcript rows over the byte limit", HistoryConfig{MaxBytes: 64}, func(v *savedScreen) { v.sealed = nil }},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			saved := good
			tt.change(&saved)
			_, want := NewScreenWithRecoveryTranscript(10, 1, tt.config, saved.sealed, saved.tail, saved.transcript)
			require.Error(t, want)
			restored, err := NewScreenWithRestoredView(10, 1, tt.config, saved.sealed, saved.tail, saved.transcript)
			require.EqualError(t, err, want.Error())
			require.NotContains(t, err.Error(), "s3cret")
			require.Nil(t, restored)
		})
	}
}

// restoreTranscript encodes rows of the given widths as a transcript.
func restoreTranscript(t *testing.T, widths ...int) []byte {
	t.Helper()
	h := NewHistory(HistoryConfig{MaxRows: len(widths) + 1})
	for _, width := range widths {
		row := slices.Repeat([]renderer.Cell{{Rune: ' ', Style: renderer.DefaultStyle()}}, width)
		if width > 0 {
			row[0].Rune = 'x'
		}
		require.NoError(t, h.Append(row, LineBound{End: width, Soft: true}))
	}
	blob, err := MarshalHistory(h.SealAndView())
	require.NoError(t, err)
	return blob
}

// TestNewScreenWithRestoredViewBoundsTheGrid: a transcript that no screen
// writes must not make it allocate a huge grid.
func TestNewScreenWithRestoredViewBoundsTheGrid(t *testing.T) {
	tail, err := MarshalEmptyHistoryTail()
	require.NoError(t, err)
	tall := slices.Repeat([]int{1}, maxHistoryRows)
	tests := []struct {
		name       string
		transcript []byte
		width      int
	}{
		{"rows of several widths", restoreTranscript(t, append([]int{100_000}, tall[:1000]...)...), 80},
		{"many rows laid out wide", restoreTranscript(t, tall...), 1000},
		{"a huge width", restoreTranscript(t, 1, 1), 1 << 30},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var before, after runtime.MemStats
			runtime.ReadMemStats(&before)
			_, err := NewScreenWithRestoredView(tt.width, 24, HistoryConfig{}, nil, tail, tt.transcript)
			runtime.ReadMemStats(&after)
			require.ErrorIs(t, err, errInvalidHistory)
			require.Less(t, after.TotalAlloc-before.TotalAlloc, uint64(32<<20))
		})
	}
}

// requireIncreasingRowIDs checks the order of the IDs from history row from
// down to the view. The saved history itself need not be in order: a live screen
// gives an erased row a new ID.
func requireIncreasingRowIDs(t testing.TB, s *Screen, from int) {
	t.Helper()
	ids := []RowID{0}
	h := s.History().View()
	for y := max(from, 0); y < h.Len(); y++ {
		ids = append(ids, h.RowID(y))
	}
	ids = append(ids, s.RowIDs()...)
	if len(ids) > 1 {
		require.IsIncreasing(t, ids)
	}
}

// restoreMatchesResize compares the restored screen with the saved one resized
// while its cursor waits below its text, when the screen allows that.
func restoreMatchesResize(t testing.TB, output []byte, width, height, newW, newH int) bool {
	t.Helper()
	config := HistoryConfig{MaxRows: 1000, ChunkRows: 4}
	s := NewScreenWithHistory(width, height, config)
	s.Write(output)
	rows := height
	for rows > 0 && s.buffer.textEnd(rows-1) == 0 {
		rows--
	}
	if s.alternate != nil || rows == height || rows > 0 && s.buffer.boundaries[rows-1].Soft {
		return false
	}
	for y := rows; y < height; y++ {
		if !recoveryTranscriptFrameRowUntouched(s.frame, y, s.buffer.boundaries[y]) {
			return false
		}
	}
	saved := s.History().Len()
	restored := saveScreen(t, s).restore(t, newW, newH, config)
	requireDistinctRowIDs(t, restored)
	requireIncreasingRowIDs(t, restored, saved-1)

	s.Write([]byte("\x1b[?6l\x1b[r"))
	s.dropEscape()
	s.Row, s.Col, s.savedCursor = rows, 0, cursorState{}
	s.Resize(newW, newH)
	wantHistory, wantView := restoredText(s)
	gotHistory, gotView := restoredText(restored)
	if n := len(wantHistory); rows == 0 && n > 0 && s.History().View().Bound(n-1).Soft {
		// With nothing shown, the restored history ends its last line.
		wantHistory[n-1] = strings.TrimSuffix(wantHistory[n-1], "+")
	}
	require.Equal(t, wantHistory, gotHistory, "history of %q", output)
	require.Equal(t, wantView, gotView, "view of %q", output)
	require.Equal(t, s.Row, restored.Row)
	if rows > 0 {
		for y := range newH {
			require.Equal(t, s.RowCells(y), restored.RowCells(y), "row %d of %q", y, output)
		}
	}
	return true
}

func TestNewScreenWithRestoredViewMatchesResize(t *testing.T) {
	outputs := []string{
		"", "one", "one two three four five six\r\n\x1b[31mseven 界界界界 eight\x1b[m\r\nnine",
		"1\r\n2\r\n3\r\n4\r\n5\r\n6\r\n7\r\n8\r\n9\x1b[2J\x1b[Hlast words here",
		"\x1b[41mab   \x1b[K\x1b[m\r\n\r\n界abc界abc界abc界abc\r\nz",
	}
	for i, output := range outputs {
		t.Run(fmt.Sprint(i), func(t *testing.T) {
			compared := 0
			for _, size := range [][2]int{{1, 1}, {2, 3}, {7, 2}, {12, 4}, {13, 9}, {30, 20}} {
				if restoreMatchesResize(t, []byte(output), 12, 20, size[0], size[1]) {
					compared++
				}
			}
			require.Equal(t, 6, compared)
		})
	}
}

func FuzzNewScreenWithRestoredViewMatchesResize(f *testing.F) {
	f.Add([]byte("one two three four\r\n\x1b[31m界界界 five\x1b[m\r\nsix"), uint8(8), uint8(12), uint8(5), uint8(3))
	// An erased row, then a reset: the history is not in ID order.
	f.Add([]byte("\x1b[X0000000\x1bc"), uint8('H'), uint8(172), uint8(3), uint8(161))
	// A printed "+" is not the mark of a soft row.
	f.Add([]byte("+\n"), uint8('A'), uint8(0), uint8(5), uint8(':'))
	f.Fuzz(func(t *testing.T, output []byte, width, height, newW, newH uint8) {
		if len(output) > 1024 {
			return
		}
		restoreMatchesResize(t, output, 1+int(width%24), 1+int(height%24), 1+int(newW%24), 1+int(newH%24))
	})
}

func FuzzNewScreenWithRestoredView(f *testing.F) {
	s := NewScreenWithHistory(8, 3, HistoryConfig{MaxRows: 8})
	s.Write([]byte("ab\r\n界界界界界\r\n\x1b[31mc\x1b[?1049hd"))
	saved := saveScreen(f, s)
	f.Add(saved.transcript, saved.tail, uint8(5), uint8(2))
	f.Add(saved.tail, saved.transcript, uint8(0), uint8(9))
	f.Fuzz(func(t *testing.T, transcript, tail []byte, width, height uint8) {
		s, err := NewScreenWithRestoredView(int(width%32), int(height%12), HistoryConfig{MaxRows: 16, ChunkRows: 4}, nil, tail, transcript)
		if err != nil {
			return
		}
		s.Write([]byte("x界\x1b[2@\x1b[P\x1bMy\r\n\n\n\n\n\x1b7\x1b[?1049hz\x1b[?1049l"))
		s.Resize(3, 2)
		s.Resize(11, 6)
		if s.Columns() > 0 {
			if _, err := s.MarshalLive(); err != nil {
				// Only an ID space close to its end cannot be saved.
				require.Greater(t, s.nextRowID, maxLiveRowID)
			}
		}
	})
}

// TestNewScreenWithRestoredViewAcrossReboots saves and reopens the same pane
// several times, at changing sizes.
func TestNewScreenWithRestoredViewAcrossReboots(t *testing.T) {
	config := HistoryConfig{MaxRows: 200, ChunkRows: 4}
	s := NewScreenWithHistory(20, 4, config)
	var want []string
	for i, width := range []int{20, 7, 30, 3, 20} {
		s = saveScreen(t, s).restore(t, width, 4, config)
		requireDistinctRowIDs(t, s)
		line := fmt.Sprintf("boot %d of the pane", i)
		want = append(want, line)
		s.Write([]byte(line + "\r\n"))
		requireDistinctRowIDs(t, s)
	}
	s = saveScreen(t, s).restore(t, 40, 30, config)
	var text strings.Builder
	history, view := restoredText(s)
	for _, row := range append(history, view...) {
		if soft, ok := strings.CutSuffix(row, "+"); ok {
			text.WriteString(soft)
		} else {
			text.WriteString(row + "\n")
		}
	}
	// Rows cut at a space lose it here, and history rows never join again.
	require.Equal(t, strings.ReplaceAll(strings.Join(want, ""), " ", ""),
		strings.NewReplacer(" ", "", "\n", "").Replace(text.String()))
}

// TestNewScreenWithRestoredViewOpensSavedSessions reads what vt v0.12.0 and
// v0.13.0 saved.
func TestNewScreenWithRestoredViewOpensSavedSessions(t *testing.T) {
	read := func(name string) []byte {
		data, err := os.ReadFile(filepath.Join("testdata/compat", name))
		require.NoError(t, err)
		return data
	}
	saved := savedScreen{
		sealed: [][]byte{read("sealed00.vtc"), read("sealed01.vtc"), read("sealed02.vtc")},
		tail:   read("tail.vtc"), transcript: read("transcript.vtc"),
	}
	config := HistoryConfig{MaxRows: 40}
	old, err := NewScreenWithRecoveryTranscript(9, 3, config, saved.sealed, saved.tail, saved.transcript)
	require.NoError(t, err)
	restored := saved.restore(t, 9, 30, config)
	requireDistinctRowIDs(t, restored)

	// The same rows, the last ones now in the view.
	all := restored.History().Len() + restored.Row
	require.Equal(t, old.History().Len(), all)
	view := old.History().View()
	for y := range restored.Row {
		require.Equal(t, view.RowID(restored.History().Len()+y), restored.RowID(y))
	}
}

// TestNewScreenWithRestoredViewUnderAByteLimit: a row that only the wider
// layout makes too large for the history is left out, as Resize does.
func TestNewScreenWithRestoredViewUnderAByteLimit(t *testing.T) {
	s := NewScreenWithHistory(10, 6, HistoryConfig{MaxRows: 10})
	s.Write([]byte("abcdefghijkl\r\nb\r\nc\r\nd"))
	restored := saveScreen(t, s).restore(t, 100, 2, HistoryConfig{MaxBytes: 500})
	history, view := restoredText(restored)
	require.Empty(t, history)
	require.Equal(t, []string{"d", ""}, view)
}

// TestNewScreenWithRestoredViewLargeScreen: the size of a saved screen is never
// a reason to refuse it at its own width.
func TestNewScreenWithRestoredViewLargeScreen(t *testing.T) {
	s := NewScreen(200, 300)
	s.history = NewHistory(HistoryConfig{MaxRows: 10})
	for y := range 300 {
		s.Write(fmt.Appendf(nil, "\x1b[%d;1Hrow", y+1))
	}
	s.Write([]byte("\x1b[?1049h\x1b[300;1Halternate"))
	restored := saveScreen(t, s).restore(t, 200, 300, HistoryConfig{MaxRows: 1000})
	require.Equal(t, 301, restored.History().Len())
}

// TestNewScreenWithRestoredViewDecodesWideRowsOnce: a row as wide as the codec
// allows takes its cells only once beside the grids of the layout.
func TestNewScreenWithRestoredViewDecodesWideRowsOnce(t *testing.T) {
	tail, err := MarshalEmptyHistoryTail()
	require.NoError(t, err)
	const columns = 200_000
	transcript := restoreTranscript(t, columns)
	allocated := func(restore func() (*Screen, error)) uint64 {
		var before, after runtime.MemStats
		runtime.ReadMemStats(&before)
		_, err := restore()
		runtime.ReadMemStats(&after)
		require.NoError(t, err)
		return after.TotalAlloc - before.TotalAlloc
	}
	config := HistoryConfig{MaxRows: 5000}
	former := allocated(func() (*Screen, error) {
		return NewScreenWithRecoveryTranscript(80, 24, config, nil, tail, transcript)
	})
	view := allocated(func() (*Screen, error) {
		return NewScreenWithRestoredView(80, 24, config, nil, tail, transcript)
	})
	require.Less(t, view, former*5/2)
}

// restoreWithNextRowID restores an empty transcript and a tail whose next row ID
// is next.
func restoreWithNextRowID(t *testing.T, width, height int, next RowID) (*Screen, error) {
	t.Helper()
	tail, err := MarshalHistory(HistoryView{nextRowID: next})
	require.NoError(t, err)
	empty, err := MarshalEmptyHistoryTail()
	require.NoError(t, err)
	return NewScreenWithRestoredView(width, height, HistoryConfig{MaxRows: 8}, nil, tail, empty)
}

// TestNewScreenWithRestoredViewRowIDSpace: an accepted screen can scroll and be
// saved, and a next row ID too close to the end of the space is refused.
func TestNewScreenWithRestoredViewRowIDSpace(t *testing.T) {
	const limit = maxLiveRowID - restoredViewRowIDs
	tests := []struct {
		name          string
		width, height int
		next          RowID
		ok            bool
	}{
		{"at the limit", 8, 3, limit - 3, true},
		{"over the limit by the height", 8, 3, limit - 2, false},
		{"over the limit", 8, 3, limit + 1, false},
		{"end of the space", 8, 3, ^RowID(0) - 2, false},
		{"no view, at the limit", 0, 0, limit, true},
		{"no view, over the limit", 0, 0, limit + 2, false},
		{"no columns, end of the space", 0, 3, ^RowID(0) - 8, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			s, err := restoreWithNextRowID(t, tt.width, tt.height, tt.next)
			if !tt.ok {
				require.ErrorIs(t, err, errInvalidHistory)
				return
			}
			require.NoError(t, err)
			if tt.width > 0 {
				s.Write([]byte(strings.Repeat("x\r\n", 20)))
				_, err = s.MarshalLive()
				require.NoError(t, err)
			}
		})
	}
}

// TestNewScreenWithRestoredViewStartsANewLine: a wrapped history row with
// nothing shown below it must not run into what the new program prints.
func TestNewScreenWithRestoredViewStartsANewLine(t *testing.T) {
	config := HistoryConfig{MaxRows: 100, ChunkRows: 2}
	for _, tt := range []struct {
		name   string
		sealed bool
		width  int
	}{
		{name: "row in the tail", width: 10},
		{name: "row in a sealed chunk", sealed: true, width: 10},
		{name: "no view", width: 0},
		{name: "no view, sealed", sealed: true, width: 0},
	} {
		t.Run(tt.name, func(t *testing.T) {
			s := NewScreenWithHistory(10, 2, config)
			// The wrapped row is in the history, its end is erased with the screen.
			s.Write([]byte("abcdefghijk\r\n\x1b[2J"))
			require.True(t, s.History().View().Bound(0).Soft)
			if tt.sealed {
				s.History().SealAndView()
			}
			saved := saveScreen(t, s)
			require.Equal(t, tt.sealed, len(saved.sealed) == 1)
			restored := saved.restore(t, tt.width, 2, config)

			h := restored.History().View()
			require.Positive(t, h.Len())
			for y := range h.Len() {
				old := s.History().View()
				require.Equal(t, old.Row(y), h.Row(y))
				require.Equal(t, y < h.Len()-1 && old.Bound(y).Soft, h.Bound(y).Soft, "row %d", y)
			}
		})
	}
}

// TestNewScreenWithRestoredViewSavedEdges covers saved states that need the
// restored rows to be numbered, or ended, anew.
func TestNewScreenWithRestoredViewSavedEdges(t *testing.T) {
	config := HistoryConfig{MaxRows: 100}
	t.Run("history above an erased row", func(t *testing.T) {
		// The erased first row has a higher ID than the row below it.
		s := NewScreenWithHistory(10, 3, config)
		s.Write([]byte("a\r\nb\r\nc\x1b[H\x1b[2Ka\x1b[3;1H\r\nd"))
		restored := saveScreen(t, s).restore(t, 10, 5, config)
		requireIncreasingRowIDs(t, restored, 0)
	})
	t.Run("last row left wrapping", func(t *testing.T) {
		s := NewScreenWithHistory(10, 4, config)
		s.Write([]byte("abcdefghijk\x1b[44m\x1b[2K"))
		require.True(t, s.LineBounds()[0].Soft)
		restored := saveScreen(t, s).restore(t, 10, 4, config)
		require.False(t, restored.LineBounds()[0].Soft)
	})
	t.Run("history IDs above the transcript", func(t *testing.T) {
		row := []renderer.Cell{{Rune: 'x', Style: renderer.DefaultStyle()}}
		blob := func(id RowID) []byte {
			h := NewHistory(config)
			require.NoError(t, h.AppendWithID(row, LineBound{End: 1}, id))
			data, err := MarshalHistory(h.View())
			require.NoError(t, err)
			return data
		}
		restored, err := NewScreenWithRestoredView(4, 3, config, nil, blob(1000), blob(1))
		require.NoError(t, err)
		requireDistinctRowIDs(t, restored)
		requireIncreasingRowIDs(t, restored, 0)
	})
}

// TestNewScreenWithRestoredViewSmallLimits: of the rows leaving the view, the
// history keeps the newest that fit. A row of ten cells costs 164 bytes, and a
// page 32 more.
func TestNewScreenWithRestoredViewSmallLimits(t *testing.T) {
	s := NewScreenWithHistory(10, 4, HistoryConfig{MaxRows: 100})
	s.Write([]byte("1\r\n2\r\n3\r\n4\r\n5\r\n6\r\n7\r\n8\r\n9"))
	saved := saveScreen(t, s)
	tests := []struct {
		name   string
		config HistoryConfig
		want   []string
	}{
		{"rows", HistoryConfig{MaxRows: 3, ChunkRows: 2}, []string{"5", "6", "7"}},
		{"bytes of one page", HistoryConfig{MaxBytes: 32 + 3*164}, []string{"5", "6", "7"}},
		{"a byte short", HistoryConfig{MaxBytes: 31 + 3*164}, []string{"6", "7"}},
		{"bytes of pages of a row", HistoryConfig{MaxBytes: 32 + 3*164, ChunkRows: 1}, []string{"6", "7"}},
		{"rows first", HistoryConfig{MaxRows: 1, MaxBytes: 1000}, []string{"7"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			restored := saved.restore(t, 10, 3, tt.config)
			history, view := restoredText(restored)
			require.Equal(t, tt.want, history)
			require.Equal(t, []string{"8", "9", ""}, view)
		})
	}
}
