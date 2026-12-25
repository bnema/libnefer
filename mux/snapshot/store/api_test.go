package store

import (
	"crypto/sha256"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"bnema.dev/libnefer/mux/snapshot"

	"github.com/stretchr/testify/require"
)

// real I/O: reads and writes real files in temp directories.
func TestNewMakesDirectoryAbsoluteAndClean(t *testing.T) {
	parent := t.TempDir()
	require.NoError(t, os.Chmod(parent, 0o700))
	want := filepath.Join(parent, "repo")
	require.NoError(t, os.Mkdir(want, 0o700))
	publication := repositoryPublication(t, "work", 1, []byte("one"))
	for _, tt := range []struct{ name, cwd, dir string }{
		{name: "dot", cwd: want, dir: "."},
		{name: "relative", cwd: parent, dir: "repo"},
		{name: "unclean", cwd: parent, dir: "./repo/../repo"},
		{name: "trailing slash", cwd: parent, dir: want + "/"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Chdir(tt.cwd)
			repo, err := New(tt.dir, nil)
			require.NoError(t, err)
			require.Equal(t, want, repo.dir)
			// Later calls do not depend on the working directory.
			t.Chdir(t.TempDir())
			require.NoError(t, repo.Publish(t.Context(), publication))
			_, err = loadPublication(t.Context(), repo, publication)
			require.NoError(t, err)
		})
	}
}

func TestNewRejectsUnusableDirectory(t *testing.T) {
	t.Parallel()
	for _, dir := range []string{"", "/", "//"} {
		_, err := New(dir, nil)
		require.Error(t, err, "%q", dir)
	}
}

// real I/O: reads and writes real files in temp directories.
func TestCurrent(t *testing.T) {
	t.Parallel()
	repo := newRepository(t, privateDir(t))
	first := repositoryPublication(t, "work", 1, []byte("one"))
	id := first.IncarnationID

	_, err := repo.Current(t.Context(), id)
	require.ErrorIs(t, err, os.ErrNotExist)

	require.NoError(t, repo.Publish(t.Context(), first))
	second := repositoryPublicationAfter(t, repo, "work", 2, []byte("two"))
	require.NoError(t, repo.Publish(t.Context(), second))

	ref, err := repo.Current(t.Context(), id)
	require.NoError(t, err)
	require.Equal(t, snapshot.CheckpointRef{Generation: 2, ManifestDigest: sha256.Sum256(second.Manifest)}, ref)
	loaded, err := repo.LoadCheckpoint(t.Context(), id, "work", ref)
	require.NoError(t, err)
	require.Equal(t, second.ParentCheckpoint, loaded.ParentCheckpoint)

	_, err = repo.Current(t.Context(), snapshot.IncarnationID{})
	require.Error(t, err)

	require.NoError(t, os.WriteFile(repo.headPath(id), []byte("damaged"), 0o600))
	_, err = repo.Current(t.Context(), id)
	require.ErrorIs(t, err, ErrInvalidHEAD)
	require.NotErrorIs(t, err, ErrCorrupt)
}

// real I/O: reads and writes real files in temp directories.
func TestPublishErrorKinds(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		name    string
		publish func(t *testing.T, repo *Repository, first snapshot.Publication) error
		want    error
	}{
		{name: "other content of the current generation", want: ErrConflict, publish: func(t *testing.T, repo *Repository, _ snapshot.Publication) error {
			return repo.Publish(t.Context(), repositoryPublication(t, "work", 1, []byte("other")))
		}},
		{name: "generation out of order", want: ErrConflict, publish: func(t *testing.T, repo *Repository, first snapshot.Publication) error {
			parent := &snapshot.CheckpointRef{Generation: 2, ManifestDigest: sha256.Sum256(first.Manifest)}
			return repo.Publish(t.Context(), incarnationPublication(t, first.IncarnationID, "work", 3, parent))
		}},
		{name: "first generation is not 1", want: ErrConflict, publish: func(t *testing.T, repo *Repository, first snapshot.Publication) error {
			parent := &snapshot.CheckpointRef{Generation: 1, ManifestDigest: sha256.Sum256(first.Manifest)}
			return repo.Publish(t.Context(), incarnationPublication(t, snapshot.IncarnationID{9}, "work", 2, parent))
		}},
		{name: "other parent", want: ErrParentMismatch, publish: func(t *testing.T, repo *Repository, first snapshot.Publication) error {
			parent := &snapshot.CheckpointRef{Generation: 1, ManifestDigest: snapshot.Digest{9}}
			return repo.Publish(t.Context(), incarnationPublication(t, first.IncarnationID, "work", 2, parent))
		}},
		{name: "unsupplied object", want: ErrCorrupt, publish: func(t *testing.T, repo *Repository, _ snapshot.Publication) error {
			next := repositoryPublicationAfter(t, repo, "work", 2, []byte("two"))
			next.Objects = nil
			return repo.Publish(t.Context(), next)
		}},
		{name: "invalid stored object", want: ErrCorrupt, publish: func(t *testing.T, repo *Repository, first snapshot.Publication) error {
			next := repositoryPublicationAfter(t, repo, "work", 2, []byte("two"))
			path := repo.objectPath(first.IncarnationID, next.Objects[0].Digest)
			require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o700))
			require.NoError(t, os.WriteFile(path, []byte("damaged"), 0o600))
			return repo.Publish(t.Context(), next)
		}},
		{name: "damaged current manifest", want: ErrCorrupt, publish: func(t *testing.T, repo *Repository, first snapshot.Publication) error {
			next := repositoryPublicationAfter(t, repo, "work", 2, []byte("two"))
			require.NoError(t, os.WriteFile(repo.manifestPath(first.IncarnationID, 1), []byte("damaged"), 0o600))
			return repo.Publish(t.Context(), next)
		}},
		{name: "missing current manifest", want: os.ErrNotExist, publish: func(t *testing.T, repo *Repository, first snapshot.Publication) error {
			next := repositoryPublicationAfter(t, repo, "work", 2, []byte("two"))
			require.NoError(t, os.Remove(repo.manifestPath(first.IncarnationID, 1)))
			return repo.Publish(t.Context(), next)
		}},
		{name: "damaged HEAD", want: ErrInvalidHEAD, publish: func(t *testing.T, repo *Repository, first snapshot.Publication) error {
			require.NoError(t, os.WriteFile(repo.headPath(first.IncarnationID), []byte("damaged"), 0o600))
			return repo.Publish(t.Context(), first)
		}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			repo := newRepository(t, privateDir(t))
			first := repositoryPublication(t, "work", 1, []byte("one"))
			require.NoError(t, repo.Publish(t.Context(), first))
			require.ErrorIs(t, tt.publish(t, repo, first), tt.want)
		})
	}
}

// real I/O: reads and writes real files in temp directories.
func TestLoadAndCollectErrorKinds(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		name   string
		damage func(t *testing.T, repo *Repository, pub snapshot.Publication)
		want   []error
		not    error
	}{
		{name: "missing object", want: []error{ErrCorrupt, os.ErrNotExist}, damage: func(t *testing.T, repo *Repository, pub snapshot.Publication) {
			require.NoError(t, os.Remove(repo.objectPath(pub.IncarnationID, pub.Objects[0].Digest)))
		}},
		{name: "invalid object", want: []error{ErrCorrupt}, damage: func(t *testing.T, repo *Repository, pub snapshot.Publication) {
			require.NoError(t, os.WriteFile(repo.objectPath(pub.IncarnationID, pub.Objects[0].Digest), []byte("damaged"), 0o600))
		}},
		{name: "manifest digest", want: []error{ErrCorrupt}, damage: func(t *testing.T, repo *Repository, pub snapshot.Publication) {
			require.NoError(t, os.WriteFile(repo.manifestPath(pub.IncarnationID, 1), []byte("damaged"), 0o600))
		}},
		{name: "missing manifest", want: []error{os.ErrNotExist}, not: ErrCorrupt, damage: func(t *testing.T, repo *Repository, pub snapshot.Publication) {
			require.NoError(t, os.Remove(repo.manifestPath(pub.IncarnationID, 1)))
		}},
		// A refused file is not damaged content.
		{name: "unsafe object", not: ErrCorrupt, damage: func(t *testing.T, repo *Repository, pub snapshot.Publication) {
			require.NoError(t, os.Chmod(repo.objectPath(pub.IncarnationID, pub.Objects[0].Digest), 0o644))
		}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			repo := newRepository(t, privateDir(t))
			pub := repositoryPublication(t, "work", 1, []byte("one"))
			require.NoError(t, repo.Publish(t.Context(), pub))
			ref := snapshot.CheckpointRef{Generation: 1, ManifestDigest: sha256.Sum256(pub.Manifest)}
			tt.damage(t, repo, pub)

			_, err := repo.LoadCheckpoint(t.Context(), pub.IncarnationID, "work", ref)
			require.Error(t, err)
			for _, want := range tt.want {
				require.ErrorIs(t, err, want)
			}
			if tt.not != nil {
				require.NotErrorIs(t, err, tt.not)
			}
		})
	}
}

// real I/O: reads and writes real files in temp directories.
func TestCollectReportsDamagedCommittedManifest(t *testing.T) {
	t.Parallel()
	repo := newRepository(t, privateDir(t))
	pub := repositoryPublication(t, "work", 1, []byte("one"))
	require.NoError(t, repo.Publish(t.Context(), pub))
	ref := snapshot.CheckpointRef{Generation: 1, ManifestDigest: sha256.Sum256(pub.Manifest)}
	path := repo.manifestPath(pub.IncarnationID, 1)

	require.NoError(t, os.WriteFile(path, []byte("damaged"), 0o600))
	require.ErrorIs(t, repo.CollectIncarnationGarbage(t.Context(), pub.IncarnationID, &ref), ErrCorrupt)

	require.NoError(t, os.Remove(path))
	err := repo.CollectIncarnationGarbage(t.Context(), pub.IncarnationID, &ref)
	require.ErrorIs(t, err, os.ErrNotExist)
	require.False(t, errors.Is(err, ErrCorrupt))
}

// A manifest of another version is not damaged, and its error keeps a single
// chain, so that a caller can tell it apart.
//
// real I/O: reads and writes real files in temp directories.
func TestOtherManifestVersionIsNotCorrupt(t *testing.T) {
	t.Parallel()
	repo := newRepository(t, privateDir(t))
	pub := repositoryPublication(t, "work", 1, []byte("one"))
	require.NoError(t, repo.Publish(t.Context(), pub))
	manifest := append([]byte(nil), pub.Manifest...)
	manifest[5]++
	require.NoError(t, os.WriteFile(repo.manifestPath(pub.IncarnationID, 1), manifest, 0o600))

	_, err := repo.LoadCheckpoint(t.Context(), pub.IncarnationID, "work", snapshot.CheckpointRef{Generation: 1, ManifestDigest: sha256.Sum256(manifest)})

	require.ErrorIs(t, err, snapshot.ErrBadVersion)
	require.NotErrorIs(t, err, ErrCorrupt)
}
