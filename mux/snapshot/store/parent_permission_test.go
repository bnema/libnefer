package store

import (
	"os"
	"path/filepath"
	"testing"

	"bnema.dev/libnefer/mux/snapshot"

	"github.com/stretchr/testify/require"
)

// A repository may sit in a directory that this process can only search, as one
// prepared by another user. Nothing there needs a sync.
//
// real I/O: reads and writes real files in temp directories.
func TestSearchOnlyParentOfExistingRepository(t *testing.T) {
	t.Parallel()
	if os.Geteuid() == 0 {
		t.Skip("root ignores directory permissions")
	}
	repo := newRepository(t, privateDir(t))
	require.NoError(t, os.Mkdir(repo.dir, 0o700))
	parent := filepath.Dir(repo.dir)
	require.NoError(t, os.Chmod(parent, 0o100))
	t.Cleanup(func() { require.NoError(t, os.Chmod(parent, 0o700)) })
	publication := repositoryPublication(t, "work", 1, []byte("one"))
	ref := snapshot.CheckpointRef{Generation: 1, ManifestDigest: snapshot.ManifestDigest(publication.Manifest)}

	require.NoError(t, repo.Publish(t.Context(), publication), "first publication")
	require.NoError(t, repo.Publish(t.Context(), publication), "replay")
	require.NoError(t, os.Remove(repo.headPath(publication.IncarnationID)))
	require.NoError(t, repo.ReconcileCheckpoint(t.Context(), publication.IncarnationID, ref), "HEAD repair")
}
