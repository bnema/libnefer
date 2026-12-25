package store

import (
	"crypto/sha256"
	"os"
	"path/filepath"
	"testing"

	"bnema.dev/libnefer/mux/snapshot"

	"github.com/stretchr/testify/require"
)

// real I/O: reads and writes real files in temp directories.
func TestCollectRemovesOnlyLeftoverTemporaryFiles(t *testing.T) {
	t.Parallel()
	for _, committed := range []bool{true, false} {
		repo := newRepository(t, privateDir(t))
		publication := repositoryPublication(t, "work", 1, []byte("one"))
		require.NoError(t, repo.Publish(t.Context(), publication))
		id := publication.IncarnationID
		session := repo.sessionPath(id)
		shard := filepath.Dir(repo.objectPath(id, publication.Objects[0].Digest))
		var temporary, others []string
		for _, dir := range []string{session, filepath.Join(session, repositoryGenerations), shard} {
			temporary = append(temporary, filepath.Join(dir, ".tmp-0123456789abcdef"))
			others = append(others, filepath.Join(dir, "tmp-kept"), filepath.Join(dir, ".tmpkept"))
			require.NoError(t, os.Mkdir(filepath.Join(dir, ".tmp-directory"), 0o700))
			require.NoError(t, os.Symlink("tmp-kept", filepath.Join(dir, ".tmp-link")))
		}
		for _, path := range append(append([]string(nil), temporary...), others...) {
			require.NoError(t, os.WriteFile(path, []byte("left"), 0o600))
		}
		keep := snapshot.CheckpointRef{}
		if committed {
			keep = snapshot.CheckpointRef{Generation: 1, ManifestDigest: sha256.Sum256(publication.Manifest)}
		}

		require.NoError(t, repo.CollectIncarnationGarbage(t.Context(), id, &keep))

		for _, path := range temporary {
			_, err := os.Lstat(path)
			require.ErrorIs(t, err, os.ErrNotExist, path)
			for _, name := range []string{".tmp-directory", ".tmp-link"} {
				_, err = os.Lstat(filepath.Join(filepath.Dir(path), name))
				require.NoError(t, err, name)
			}
		}
		for _, path := range others {
			_, err := os.Lstat(path)
			require.NoError(t, err, path)
		}
	}
}
