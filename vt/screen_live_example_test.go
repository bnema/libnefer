package vt_test

import (
	"fmt"
	"strings"
	"testing"

	vt "bnema.dev/libnefer/vt"
	"github.com/stretchr/testify/require"
)

// saveTerminal returns what another process needs to show screen again: the
// live screen, and one blob per page of history plus the tail. Nothing may
// change screen between MarshalLive and SealAndView; a concurrent program holds
// its lock over both and encodes the view afterwards.
func saveTerminal(screen *vt.Screen) (live []byte, history [][]byte, err error) {
	live, err = screen.MarshalLive()
	if err != nil {
		return nil, nil, err
	}
	sealed, tail, err := vt.MarshalSealedHistory(screen.History().SealAndView())
	if err != nil {
		return nil, nil, err
	}
	return live, append(sealed, tail), nil
}

func restoreTerminal(live []byte, history [][]byte, config vt.HistoryConfig) (*vt.Screen, error) {
	views := make([]vt.HistoryView, len(history))
	for i, blob := range history {
		view, err := vt.UnmarshalHistory(blob)
		if err != nil {
			return nil, err
		}
		views[i] = view
	}
	return vt.RestoreLive(live, config, views...)
}

func ExampleRestoreLive() {
	config := vt.HistoryConfig{MaxRows: 100}
	screen := vt.NewScreenWithHistory(20, 2, config)
	screen.Write([]byte("first\r\nsecond\r\nthird \x1b[3")) // cut in a sequence

	live, history, err := saveTerminal(screen)
	if err != nil {
		panic(err)
	}
	restored, err := restoreTerminal(live, history, config)
	if err != nil {
		panic(err)
	}
	restored.Write([]byte("1mred"))

	for y := range restored.Rows() {
		var line strings.Builder
		for x := range restored.Columns() {
			line.WriteRune(restored.Cell(x, y).Rune)
		}
		fmt.Println(strings.TrimRight(line.String(), " "))
	}
	fmt.Println("history rows:", restored.History().Len())
	// Output:
	// second
	// third red
	// history rows: 1
}

// TestRestoreLiveCarriesLargestHistories checks that the history codec, blob by
// blob, carries histories under a byte or row limit: its ceilings apply to each
// blob, and a blob holds one page of at most 256 rows. The first case is the
// widest page within 1000 columns, with a style per cell.
func TestRestoreLiveCarriesLargestHistories(t *testing.T) {
	tests := []struct {
		name    string
		columns int
		config  vt.HistoryConfig
		styled  bool
	}{
		{name: "one page, 1000 columns, a style per cell", columns: 1000, config: vt.HistoryConfig{MaxRows: 256}, styled: true},
		{name: "byte limit", columns: 200, config: vt.HistoryConfig{MaxBytes: 256 << 10, MaxRows: 10_000, ChunkRows: 16}},
		{name: "row limit", columns: 20, config: vt.HistoryConfig{MaxBytes: 64 << 20, MaxRows: 100}},
		{name: "one row per page", columns: 20, config: vt.HistoryConfig{MaxRows: 100, ChunkRows: 1}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if raceEnabled && tt.styled {
				t.Skip("single goroutine, and slow under -race")
			}
			screen := vt.NewScreenWithHistory(tt.columns, 2, tt.config)
			var line []byte
			for x := range tt.columns {
				if tt.styled {
					line = fmt.Appendf(line, "\x1b[38;2;%d;%d;1m", x/256, x%256)
				}
				line = append(line, 'x')
			}
			line = append(line, "\r\n"...)
			history := screen.History()
			// Write until a limit evicts, or the row limit is reached.
			for written := 0; history.Len() == max(written-1, 0) && history.Len() < tt.config.MaxRows; written++ {
				screen.Write(line)
			}
			live, blobs, err := saveTerminal(screen)
			require.NoError(t, err)
			restored, err := restoreTerminal(live, blobs, tt.config)
			require.NoError(t, err)

			want, got := history.View(), restored.History().View()
			require.Equal(t, want.Len(), got.Len())
			require.Equal(t, history.LogicalBytes(), restored.History().LogicalBytes())
			require.Equal(t, history.NextRowID(), restored.History().NextRowID())
			if tt.config.MaxRows == 10_000 {
				require.Less(t, want.Len(), tt.config.MaxRows, "the byte limit was not reached")
			} else {
				require.Equal(t, tt.config.MaxRows, want.Len())
			}
			if tt.styled {
				require.Len(t, blobs, 2, "one page and the tail")
			}
			for i := range want.Len() {
				require.Equal(t, want.RowID(i), got.RowID(i))
				require.Equal(t, want.Bound(i), got.Bound(i))
			}
			for _, i := range []int{0, want.Len() / 2, want.Len() - 1} {
				require.Equal(t, want.Row(i), got.Row(i))
			}
			// The saved history was sealed: both evict the same rows from now on.
			for range 30 {
				screen.Write(line)
				restored.Write(line)
			}
			require.Equal(t, history.Len(), restored.History().Len())
			require.Equal(t, history.LogicalBytes(), restored.History().LogicalBytes())
			require.Equal(t, history.View().RowID(0), restored.History().View().RowID(0))
		})
	}
}
