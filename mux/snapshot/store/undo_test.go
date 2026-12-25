package store

import (
	"os"
	"testing"

	"bnema.dev/libnefer/mux/snapshot"

	"github.com/stretchr/testify/require"
)

// A publication whose record was not written is undone by a collection with the
// recorded reference, or a zero one when nothing was recorded.
//
// real I/O: reads and writes real files in temp directories.
func TestCollectionUndoesUnrecordedPublication(t *testing.T) {
	t.Parallel()
	for _, recorded := range []bool{true, false} {
		repo := newRepository(t, privateDir(t))
		id := snapshot.IncarnationID{1}
		screen := testScreen("1\r\n2\r\n3\r\n4\r\n5\r\n6")
		var encoder snapshot.Encoder
		var previous *snapshot.Publication
		var record snapshot.CheckpointRef
		if recorded {
			build, m, publication := encodedPublication(t, &encoder, screen, id, nil)
			require.NoError(t, repo.Publish(t.Context(), publication))
			build.Commit(m)
			previous = &publication
			record = snapshot.CheckpointRef{Generation: 1, ManifestDigest: snapshot.ManifestDigest(publication.Manifest)}
		}
		screen.Write([]byte("\r\n7\r\n8\r\n9"))
		_, _, lost := encodedPublication(t, &encoder, screen, id, previous)
		require.NoError(t, repo.Publish(t.Context(), lost))

		require.NoError(t, repo.CollectIncarnationGarbage(t.Context(), id, &record))

		current, err := repo.Current(t.Context(), id)
		if recorded {
			require.NoError(t, err)
			require.Equal(t, record, current)
		} else {
			require.ErrorIs(t, err, os.ErrNotExist)
		}
		require.NoFileExists(t, repo.manifestPath(id, lost.Generation))
		screen.Write([]byte("\r\nA\r\nB\r\nC"))
		_, _, next := encodedPublication(t, &encoder, screen, id, previous)
		require.NoError(t, repo.Publish(t.Context(), next))
		_, err = loadPublication(t.Context(), repo, next)
		require.NoError(t, err)
	}
}
