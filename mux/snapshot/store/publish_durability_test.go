package store

import (
	"os"
	"path/filepath"
	"testing"

	"bnema.dev/libnefer/mux/snapshot"

	"github.com/stretchr/testify/require"
)

// refuseSync makes dir fail to open, hence to sync. It only suits a directory
// that the tested call does not traverse below the repository root: os.Root
// needs to open those too.
func refuseSync(t *testing.T, dir string) {
	t.Helper()
	if os.Geteuid() == 0 {
		t.Skip("root ignores directory permissions")
	}
	require.NoError(t, os.Chmod(dir, 0o300))
	t.Cleanup(func() { require.NoError(t, os.Chmod(dir, 0o700)) })
}

// The repository may be an entry that an interrupted Publish never synced: no
// first HEAD is written until its parent is.
//
// real I/O: reads and writes real files in temp directories.
func TestFirstPublishSyncsReusedDirectoriesBeforeHead(t *testing.T) {
	t.Parallel()
	repo := newRepository(t, privateDir(t))
	publication := repositoryPublication(t, "work", 1, []byte("one"))
	require.NoError(t, repo.Publish(t.Context(), publication))
	require.NoError(t, os.Remove(repo.headPath(publication.IncarnationID)))
	refuseSync(t, filepath.Dir(repo.dir))

	require.ErrorIs(t, repo.Publish(t.Context(), publication), os.ErrPermission)

	_, err := os.Lstat(repo.headPath(publication.IncarnationID))
	require.ErrorIs(t, err, os.ErrNotExist)
}

// real I/O: reads and writes real files in temp directories.
func TestHeadRepairSyncsBeforeHead(t *testing.T) {
	t.Parallel()
	repo := newRepository(t, privateDir(t))
	publication := repositoryPublication(t, "work", 1, []byte("one"))
	require.NoError(t, repo.Publish(t.Context(), publication))
	require.NoError(t, os.Remove(repo.headPath(publication.IncarnationID)))
	ref := snapshot.CheckpointRef{Generation: 1, ManifestDigest: snapshot.ManifestDigest(publication.Manifest)}
	refuseSync(t, filepath.Dir(repo.dir))

	require.ErrorIs(t, repo.ReconcileCheckpoint(t.Context(), publication.IncarnationID, ref), os.ErrPermission)

	_, err := os.Lstat(repo.headPath(publication.IncarnationID))
	require.ErrorIs(t, err, os.ErrNotExist)
}

// The directories under the current HEAD were synced by whoever wrote it.
//
// real I/O: reads and writes real files in temp directories.
func TestNextPublishDoesNotSyncDirectoriesAgain(t *testing.T) {
	t.Parallel()
	repo := newRepository(t, privateDir(t))
	require.NoError(t, repo.Publish(t.Context(), repositoryPublication(t, "work", 1, []byte("one"))))
	next := repositoryPublicationAfter(t, repo, "work", 2, []byte("two"))
	refuseSync(t, filepath.Dir(repo.dir))

	require.NoError(t, repo.Publish(t.Context(), next))
}

// real I/O: reads and writes real files in temp directories.
func TestReplayedPublishSyncs(t *testing.T) {
	t.Parallel()
	repo := newRepository(t, privateDir(t))
	publication := repositoryPublication(t, "work", 1, []byte("one"))
	require.NoError(t, repo.Publish(t.Context(), publication))
	refuseSync(t, filepath.Dir(repo.dir))

	require.ErrorIs(t, repo.Publish(t.Context(), publication), os.ErrPermission)
}

// real I/O: reads and writes real files in temp directories.
func TestReconcileMatchingHeadSyncs(t *testing.T) {
	t.Parallel()
	repo := newRepository(t, privateDir(t))
	publication := repositoryPublication(t, "work", 1, []byte("one"))
	require.NoError(t, repo.Publish(t.Context(), publication))
	ref := snapshot.CheckpointRef{Generation: 1, ManifestDigest: snapshot.ManifestDigest(publication.Manifest)}
	refuseSync(t, filepath.Dir(repo.manifestPath(publication.IncarnationID, 1)))

	require.ErrorIs(t, repo.ReconcileCheckpoint(t.Context(), publication.IncarnationID, ref), os.ErrPermission)
}
