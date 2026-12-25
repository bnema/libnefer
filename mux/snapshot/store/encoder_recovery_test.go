package store

import (
	"testing"

	"bnema.dev/libnefer/mux/snapshot"

	"github.com/stretchr/testify/require"
)

// What an Encoder remembers is gone once a collection removed it: only
// generation 1 without a parent can follow, encoded by a new Encoder.
//
// real I/O: reads and writes real files in temp directories.
func TestEncoderAfterRemoval(t *testing.T) {
	t.Parallel()
	for name, keep := range map[string]*snapshot.CheckpointRef{"incarnation removed": nil, "zero reference": {}} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			repo := newRepository(t, privateDir(t))
			id := snapshot.IncarnationID{1}
			screen := testScreen("1\r\n2\r\n3\r\n4\r\n5\r\n6")
			var encoder snapshot.Encoder
			var previous *snapshot.Publication
			for range 2 {
				build, m, publication := encodedPublication(t, &encoder, screen, id, previous)
				require.NoError(t, repo.Publish(t.Context(), publication))
				build.Commit(m)
				previous = &publication
			}
			require.NoError(t, repo.CollectIncarnationGarbage(t.Context(), id, keep))

			var fresh snapshot.Encoder
			_, _, third := encodedPublication(t, &fresh, screen, id, previous)
			require.ErrorIs(t, repo.Publish(t.Context(), third), ErrConflict)
			_, _, remembered := encodedPublication(t, &encoder, screen, id, nil)
			require.ErrorIs(t, repo.Publish(t.Context(), remembered), ErrCorrupt)
			_, _, first := encodedPublication(t, &fresh, screen, id, nil)
			require.NoError(t, repo.Publish(t.Context(), first))
		})
	}
}
