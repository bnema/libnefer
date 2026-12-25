package vt

import (
	"testing"

	renderer "bnema.dev/libnefer/vt/core"
	"github.com/stretchr/testify/require"
)

func eraseScrollbackScreen(t *testing.T) (*Screen, HistoryConfig) {
	t.Helper()
	config := HistoryConfig{MaxRows: 100, ChunkRows: 4}
	screen := NewScreenWithHistory(4, 3, config)
	for range 8 {
		screen.Write([]byte("abcd\r\n"))
	}
	// A line wrapping from history onto the screen, and a pending wrap.
	screen.Write([]byte("\x1b[31m123456789ABCDEFG"))
	history := screen.History().View()
	require.True(t, history.Bound(history.Len()-1).Soft, "the line starts in history")
	return screen, config
}

func TestScreenEraseScrollback(t *testing.T) {
	screen, _ := eraseScrollbackScreen(t)
	history := screen.History()
	for range 3 { // make some pages cold
		_, err := history.CompressIdle(100)
		require.NoError(t, err)
	}
	require.Positive(t, history.CompressionStats().ColdPages)
	view := history.View()
	rows, firstID := view.Len(), view.RowID(0)
	first := rowText(view.Row(0))
	limits, nextID := history.Limits(), history.NextRowID()
	before := screen.Snapshot()
	row, col, style := screen.Row, screen.Col, screen.Style
	generation := screen.CaptureDamage().Generation
	screen.OnLineEvicted = func([]renderer.Cell) { t.Fatal("erased rows are not evicted") }

	screen.Write([]byte("\x1b[3J"))

	require.Same(t, history, screen.History())
	// Nothing but the limits and the next identity is left, so nothing of the
	// erased rows is retained.
	want := NewHistory(limits)
	want.nextRowID = nextID
	require.Equal(t, want, history)
	require.Equal(t, limits, history.Limits())
	after := screen.Snapshot()
	require.Equal(t, before.frame, after.frame)
	require.Equal(t, before.RowIDs(), after.RowIDs())
	require.Equal(t, before.bounds, after.bounds)
	require.Equal(t, []any{row, col, style}, []any{screen.Row, screen.Col, screen.Style})
	require.Equal(t, generation, screen.CaptureDamage().Generation)
	require.Equal(t, rows, view.Len())
	require.Equal(t, firstID, view.RowID(0))
	require.Equal(t, first, rowText(view.Row(0)))
}

// Rows written after an erase are recorded, wrapped, compressed and saved as in
// a history which never held others.
func TestScreenHistoryWorksAfterEraseScrollback(t *testing.T) {
	screen, config := eraseScrollbackScreen(t)
	erased := screen.History().View()
	lastErased := erased.RowID(erased.Len() - 1)
	screen.Write([]byte("\x1b[3J"))

	screen.Resize(8, 3)
	screen.Resize(2, 3)
	screen.Resize(4, 3)
	for range 20 {
		screen.Write([]byte("\r\nwxyz"))
	}
	history := screen.History()
	for range 3 {
		_, err := history.CompressIdle(100)
		require.NoError(t, err)
	}
	view := history.View()
	require.Greater(t, view.Len(), 20)
	require.Greater(t, view.RowID(0), lastErased)
	require.Equal(t, "wxyz", rowText(view.Row(view.Len()-1)))

	sealed, tail, err := MarshalSealedHistory(history.SealAndView())
	require.NoError(t, err)
	restored, err := HistoryFromBlobs(config, sealed, tail)
	require.NoError(t, err)
	require.Equal(t, view.Len(), restored.Len())
	require.Equal(t, history.NextRowID(), restored.NextRowID())
}

func TestScreenEraseScrollbackOnAlternateScreenChangesNothing(t *testing.T) {
	screen, _ := eraseScrollbackScreen(t)
	rows := screen.History().Len()
	screen.Write([]byte("\x1b[?1049h\x1b[Halt"))
	screen.Write([]byte("\x1b[3J"))
	require.Equal(t, rows, screen.History().Len())
	require.Equal(t, "alt ", rowText(screen.RowCells(0)))
}

func TestScreenEraseScrollbackWithoutHistory(t *testing.T) {
	for _, screen := range []*Screen{NewScreen(4, 2), NewScreenWithHistory(4, 2, HistoryConfig{})} {
		screen.Write([]byte("a\r\nb\r\nc\x1b[3J"))
		require.Zero(t, screen.History().Len())
		require.Equal(t, "c   ", rowText(screen.RowCells(1)))
	}
}
