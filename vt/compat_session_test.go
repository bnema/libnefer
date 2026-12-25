package vt

import (
	"fmt"
	"testing"

	renderer "bnema.dev/libnefer/vt/core"
	"github.com/stretchr/testify/require"
)

// CompatBlobs is what a saved session holds, and one history blob with a cell
// payload.
type CompatBlobs struct {
	Sealed                    [][]byte
	Tail, Transcript, Payload []byte
}

// CompatSession saves the session that vt v0.12.0 and v0.13.0 also saved, as
// these same bytes: TestSavedSessionsStillLoad pins them.
func CompatSession(t *testing.T) CompatBlobs {
	t.Helper()
	s := NewScreenWithHistory(12, 3, HistoryConfig{MaxRows: 40, ChunkRows: 4})
	for i := range 9 {
		s.Write(fmt.Appendf(nil, "\x1b[1;3%dmline %d\x1b[0m\r\n", i%8, i))
	}
	s.Write([]byte("a long line that wraps twice over\r\n"))
	s.Write([]byte("\x1b[4:3;38;2;1;2;3;48;5;200m界界 é\x1b[0m\r\n\x1b[58;2;4;5;6m👍\x1b[0m\r\nvisible"))
	s.Resize(9, 3)
	s.Write([]byte("\r\nrows\x1b[?1049halternate"))

	var blobs CompatBlobs
	var err error
	view := s.History().SnapshotView()
	for i := range view.ChunkCount() {
		chunk, err := MarshalHistoryChunk(view.Chunk(i))
		require.NoError(t, err)
		blobs.Sealed = append(blobs.Sealed, chunk)
	}
	blobs.Tail, err = MarshalHistoryTail(view)
	require.NoError(t, err)
	blobs.Transcript, err = s.RecoveryTranscriptSnapshot().Marshal()
	require.NoError(t, err)

	payload, err := renderer.NewCellPayload("é", "https://example.invalid")
	require.NoError(t, err)
	history := NewHistory(HistoryConfig{MaxRows: 1, ChunkRows: 1})
	cell := renderer.Cell{Rune: 'e', Style: renderer.DefaultStyle(), Payload: payload}
	require.NoError(t, history.Append([]renderer.Cell{cell}, LineBound{End: 1}))
	blobs.Payload, err = MarshalHistory(history.SealAndView())
	require.NoError(t, err)
	return blobs
}
