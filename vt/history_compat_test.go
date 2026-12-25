package vt_test

import (
	"crypto/sha256"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	vt "bnema.dev/libnefer/vt"
	"bnema.dev/libnefer/vt/core"
	"github.com/stretchr/testify/require"
)

// compatRows describes every row of a history, as testdata/compat/rows.txt does.
func compatRows(h *vt.History) string {
	v := h.View()
	var b strings.Builder
	for i := range v.Len() {
		var text, cells strings.Builder
		for _, c := range v.Row(i) {
			fmt.Fprintf(&cells, "%q/%+v/%q/%q/%t ", c.Rune, c.Style, c.Payload.Grapheme(), c.Payload.Hyperlink(), c.Continuation)
			if !c.Continuation {
				text.WriteRune(c.Rune)
			}
		}
		sum := sha256.Sum256([]byte(cells.String()))
		fmt.Fprintf(&b, "%d %+v %q %x\n", v.RowID(i), v.Bound(i), text.String(), sum[:8])
	}
	fmt.Fprintf(&b, "next %d\n", h.NextRowID())
	return b.String()
}

// TestSavedSessionsStillLoad reads the history blobs and recovery transcript
// that vt v0.12.0 and v0.13.0 wrote for one session: both wrote these same
// bytes. Never regenerate them with the current code.
func TestSavedSessionsStillLoad(t *testing.T) {
	read := func(name string) []byte {
		data, err := os.ReadFile(filepath.Join("testdata/compat", name))
		require.NoError(t, err)
		return data
	}
	config := vt.HistoryConfig{MaxRows: 40, ChunkRows: 4}
	var sealed [][]byte
	for i := range 3 {
		sealed = append(sealed, read(fmt.Sprintf("sealed%02d.vtc", i)))
	}
	tail, transcript, payload := read("tail.vtc"), read("transcript.vtc"), read("payload.vtc")

	screen, err := vt.NewScreenWithRecoveryTranscript(9, 3, config, sealed, tail, transcript)
	require.NoError(t, err)
	require.Equal(t, string(read("rows.txt")), compatRows(screen.History()))
	require.Zero(t, screen.History().Erasures())

	_, err = vt.HistoryFromBlobs(config, sealed, tail)
	require.NoError(t, err)

	// The same content is still written as the same bytes.
	for _, blob := range append(sealed, tail, transcript, payload) {
		view, err := vt.UnmarshalHistory(blob)
		require.NoError(t, err)
		again, err := vt.MarshalHistory(view)
		require.NoError(t, err)
		require.Equal(t, blob, again)
	}
	view, err := vt.UnmarshalHistory(payload)
	require.NoError(t, err)
	want, err := core.NewCellPayload("é", "https://example.invalid")
	require.NoError(t, err)
	require.Equal(t, want, view.Row(0)[0].Payload)
}
