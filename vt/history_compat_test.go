package vt_test

import (
	"crypto/sha256"
	"fmt"
	"os"
	"slices"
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

// TestSavedSessionsStillLoad pins the history blobs and the recovery transcript
// of a saved session: what users saved must keep loading, so a change of these
// bytes is a change of the format.
func TestSavedSessionsStillLoad(t *testing.T) {
	config := vt.HistoryConfig{MaxRows: 40, ChunkRows: 4}
	blobs := vt.CompatSession(t)
	sealed, tail, transcript, payload := blobs.Sealed, blobs.Tail, blobs.Transcript, blobs.Payload
	var sums []string
	for _, blob := range append(slices.Clone(sealed), tail, transcript, payload) {
		sums = append(sums, fmt.Sprintf("%x", sha256.Sum256(blob)))
	}
	require.Equal(t, []string{
		"46d4eec318eab708c3ea3814142d09d0625339361bd2dbd7387281ca02f6c452", // sealed
		"779ba8547114d88f96fe280c005a4e3f01dcb820ac2a85bc68d665b9f283ae2f", // sealed
		"1fc8a24cada475acb0158eca2f5dbf34b07daaf056a4410d641037f9ccc59d70", // sealed
		"3649e0c2de4f7d3510972d17641a613753c6dbfc8aa9fee1ccf99320b5029734", // tail
		"e98d3e2d4b65dd64781408c3d91f027db7f9479c3a0706f8291575bfc7fc4bfb", // transcript
		"89534bbcdabec22e9c04d79b4841b756d882df7c0eba5e7910facef1cce27e2d", // payload
	}, sums)
	rows, err := os.ReadFile("testdata/compat/rows.txt")
	require.NoError(t, err)

	screen, err := vt.NewScreenWithRecoveryTranscript(9, 3, config, sealed, tail, transcript)
	require.NoError(t, err)
	require.Equal(t, string(rows), compatRows(screen.History()))
	require.Zero(t, screen.History().Erasures())

	_, err = vt.HistoryFromBlobs(config, sealed, tail)
	require.NoError(t, err)

	// What is loaded is written back as the same bytes.
	for _, blob := range append(slices.Clone(sealed), tail, transcript, payload) {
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
