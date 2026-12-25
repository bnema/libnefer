package store

import (
	"os"
	"path/filepath"
	"testing"

	"bnema.dev/libnefer/mux/snapshot"

	"github.com/stretchr/testify/require"
)

// leftoverRepository holds generation 1 as HEAD and the manifest of a
// generation 2 that HEAD does not name, as an interrupted Publish leaves them.
func leftoverRepository(t *testing.T) (repo *Repository, first, leftover snapshot.Publication) {
	t.Helper()
	repo = newRepository(t, privateDir(t))
	first = repositoryPublication(t, "work", 1, []byte("one"))
	require.NoError(t, repo.Publish(t.Context(), first))
	leftover = repositoryPublicationAfter(t, repo, "work", 2, []byte("leftover"))
	require.NoError(t, repo.Publish(t.Context(), leftover))
	writeHeadFor(t, repo, first)
	return repo, first, leftover
}

func writeHeadFor(t *testing.T, repo *Repository, publication snapshot.Publication) {
	t.Helper()
	head := marshalHead(publication.Generation, snapshot.ManifestDigest(publication.Manifest))
	require.NoError(t, os.WriteFile(repo.headPath(publication.IncarnationID), head, 0o600))
}

// real I/O: reads and writes real files in temp directories.
func TestPublishReplacesLeftoverManifest(t *testing.T) {
	t.Parallel()
	repo, first, leftover := leftoverRepository(t)
	next := repositoryPublicationAfter(t, repo, "work", 2, []byte("next"))

	require.NoError(t, repo.Publish(t.Context(), next))

	got, err := loadPublication(t.Context(), repo, next)
	require.NoError(t, err)
	require.Equal(t, next.Manifest, got.Manifest)
	generation, digest, err := repo.readHead(next.IncarnationID)
	require.NoError(t, err)
	require.Equal(t, uint64(2), generation)
	require.Equal(t, snapshot.Digest(snapshot.ManifestDigest(next.Manifest)), digest)
	info, err := os.Lstat(repo.manifestPath(next.IncarnationID, 2))
	require.NoError(t, err)
	require.Equal(t, os.FileMode(0o600), info.Mode())
	temporary, err := filepath.Glob(filepath.Join(repo.sessionPath(first.IncarnationID), repositoryGenerations, ".tmp-*"))
	require.NoError(t, err)
	require.Empty(t, temporary)
	_, err = loadPublication(t.Context(), repo, leftover)
	require.Error(t, err, "the replaced manifest must be gone")
}

// A crash between the replacement and HEAD leaves generation 1 intact, needing
// nothing of either generation 2.
//
// real I/O: reads and writes real files in temp directories.
func TestInterruptedReplacementKeepsCurrentCheckpoint(t *testing.T) {
	t.Parallel()
	repo, first, leftover := leftoverRepository(t)
	next := repositoryPublicationAfter(t, repo, "work", 2, []byte("next"))
	require.NoError(t, repo.Publish(t.Context(), next))
	writeHeadFor(t, repo, first)

	committed := snapshot.CheckpointRef{Generation: 1, ManifestDigest: snapshot.ManifestDigest(first.Manifest)}
	require.NoError(t, repo.CollectIncarnationGarbage(t.Context(), first.IncarnationID, &committed))

	for _, publication := range []snapshot.Publication{leftover, next} {
		_, err := os.Stat(repo.objectPath(first.IncarnationID, publication.Objects[0].Digest))
		require.ErrorIs(t, err, os.ErrNotExist)
	}
	_, err := loadPublication(t.Context(), repo, first)
	require.NoError(t, err)
}

// real I/O: reads and writes real files in temp directories.
func TestPublishRefusesUnsafeLeftoverManifest(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name   string
		damage func(t *testing.T, path string)
	}{
		{name: "mode", damage: func(t *testing.T, path string) {
			require.NoError(t, os.Chmod(path, 0o644))
		}},
		{name: "symlink", damage: func(t *testing.T, path string) {
			require.NoError(t, os.Rename(path, path+"-real"))
			require.NoError(t, os.Symlink(filepath.Base(path)+"-real", path))
		}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			repo, first, _ := leftoverRepository(t)
			next := repositoryPublicationAfter(t, repo, "work", 2, []byte("next"))
			path := repo.manifestPath(first.IncarnationID, 2)
			tt.damage(t, path)
			before, err := os.Lstat(path)
			require.NoError(t, err)

			require.Error(t, repo.Publish(t.Context(), next))

			after, err := os.Lstat(path)
			require.NoError(t, err)
			require.True(t, os.SameFile(before, after))
			generation, _, err := repo.readHead(first.IncarnationID)
			require.NoError(t, err)
			require.Equal(t, uint64(1), generation)
		})
	}
}

// real I/O: reads and writes real files in temp directories.
func TestPublishKeepsCurrentGenerationImmutable(t *testing.T) {
	t.Parallel()
	repo := newRepository(t, privateDir(t))
	first := repositoryPublication(t, "work", 1, []byte("one"))
	require.NoError(t, repo.Publish(t.Context(), first))

	other := repositoryPublication(t, "work", 1, []byte("other"))
	require.ErrorContains(t, repo.Publish(t.Context(), other), "immutable conflict")

	_, err := loadPublication(t.Context(), repo, first)
	require.NoError(t, err)
}

// Without HEAD nothing tells whether manifest 1 was ever current. A zero keep
// drops the generations, a nil one the whole incarnation.
//
// real I/O: reads and writes real files in temp directories.
func TestFirstPublicationLeftoverNeedsGarbageCollection(t *testing.T) {
	t.Parallel()
	for name, keep := range map[string]*snapshot.CheckpointRef{"zero keep": {}, "nil keep": nil} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			repo := newRepository(t, privateDir(t))
			leftover := repositoryPublication(t, "work", 1, []byte("leftover"))
			require.NoError(t, repo.Publish(t.Context(), leftover))
			require.NoError(t, os.Remove(repo.headPath(leftover.IncarnationID)))
			next := repositoryPublication(t, "work", 1, []byte("next"))

			require.ErrorContains(t, repo.Publish(t.Context(), next), "immutable conflict")
			require.NoError(t, repo.CollectIncarnationGarbage(t.Context(), next.IncarnationID, keep))
			require.NoError(t, repo.Publish(t.Context(), next))

			_, err := loadPublication(t.Context(), repo, next)
			require.NoError(t, err)
		})
	}
}
