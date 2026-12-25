package copymode

import (
	"testing"

	vt "bnema.dev/libnefer/vt"
	"github.com/stretchr/testify/require"
)

// TestModeSurvivesAnErasedHistory covers CSI 3J under an open Mode: it reads a
// snapshot, so its cursor, selection and matches stay where they were.
func TestModeSurvivesAnErasedHistory(t *testing.T) {
	screen := vt.NewScreenWithHistory(8, 2, vt.HistoryConfig{MaxRows: 16, ChunkRows: 2})
	screen.Write([]byte("one\r\ntwo\r\nthree\r\nfour\r\nfive\r\nsix"))
	mode := NewMode(NewDocument(NewSnapshotFromScreen(screen.History(), screen), testWordSeparators))
	require.True(t, mode.Search("o"))
	require.True(t, mode.StartCharacterSelection(Pos{}))
	require.True(t, mode.ExtendCharacterSelection(Pos{Row: 2, Col: 4}))
	history := screen.History()
	text, cursor, matches := mode.SelectedText(), mode.Cursor(), append([]SearchMatch(nil), mode.Searches...)
	rows, first := mode.Document().Len(), mode.Document().RowID(0)

	screen.Write([]byte("\x1b[3J"))
	require.Same(t, history, screen.History())
	require.Zero(t, history.Len())
	require.Equal(t, uint64(1), history.Erasures())
	// New rows take the place of the erased ones, and reuse no storage of them.
	for range 20 {
		screen.Write([]byte("\r\nnew"))
	}

	require.Equal(t, rows, mode.Document().Len())
	require.Equal(t, text, mode.SelectedText())
	require.Equal(t, cursor, mode.Cursor())
	require.Equal(t, matches, mode.Searches)
	require.Equal(t, matches, FindMatches(mode.Document(), "o"))
	require.True(t, mode.NextSearchMatch(1))
	require.Less(t, mode.Cursor().Row, rows)
	require.True(t, mode.Top())
	mode.Render()

	// A newer snapshot holds none of the erased rows, even with the same count.
	next := NewMode(NewDocument(NewSnapshotFromScreen(history, screen), testWordSeparators))
	require.Equal(t, -1, next.Document().FindRowID(first))
	screen.Write([]byte("\x1b[3J"))
	short := NewMode(NewDocument(NewSnapshotFromScreen(history, screen), testWordSeparators))
	require.Equal(t, 2, short.Document().Len())
	// Matches kept from before the erase do not move the cursor out of range.
	short.SetSearchMatches("o", matches, len(matches)-1)
	require.True(t, short.NextSearchMatch(-1))
	require.Less(t, short.Cursor().Row, 2)
	require.GreaterOrEqual(t, short.Cursor().Row, 0)
	short.Render()
}
