package store

import (
	"context"
	"crypto/sha256"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"bnema.dev/libnefer/mux/snapshot"

	"github.com/stretchr/testify/require"
)

// real I/O: reads and writes real files in temp directories.
func TestCollectGarbageClearsUncommittedCheckpointHead(t *testing.T) {
	t.Parallel()
	repository := newRepository(t, privateDir(t))
	publication := repositoryPublication(t, "work", 1, []byte("first checkpoint"))
	require.NoError(t, repository.Publish(context.Background(), publication))

	// Publication completed, but the caller did not record it.
	// GC knows the incarnation but has no committed checkpoint for it.
	keep := map[snapshot.IncarnationID]snapshot.CheckpointRef{publication.IncarnationID: {}}
	require.NoError(t, collectAll(context.Background(), repository, keep))
	_, err := os.Stat(repository.headPath(publication.IncarnationID))
	require.ErrorIs(t, err, os.ErrNotExist)
	require.Empty(t, garbageCollectionGenerations(t, repository, publication.IncarnationID))

	// Retrying starts from an empty repository, then the resulting checkpoint
	// can be recorded and restored.
	require.NoError(t, repository.Publish(context.Background(), publication))
	committed := snapshot.CheckpointRef{Generation: publication.Generation, ManifestDigest: sha256.Sum256(publication.Manifest)}
	keep[publication.IncarnationID] = committed
	require.NoError(t, collectAll(context.Background(), repository, keep))
	_, err = repository.LoadCheckpoint(context.Background(), publication.IncarnationID, publication.Name, committed)
	require.NoError(t, err)
}

// real I/O: reads and writes real files in temp directories.
func TestCollectIncarnationGarbageKeepsHeadPublishable(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name    string
		prepare func(t *testing.T, repository *Repository, id snapshot.IncarnationID)
	}{
		// Generation 4 reached the repository but was never recorded.
		{name: "forward orphan HEAD is rewound", prepare: func(*testing.T, *Repository, snapshot.IncarnationID) {}},
		{name: "missing HEAD is restored", prepare: func(t *testing.T, repository *Repository, id snapshot.IncarnationID) {
			require.NoError(t, os.Remove(repository.headPath(id)))
		}},
		// An interrupted earlier pass must never leave HEAD naming a removed
		// manifest: HEAD is reconciled before generations are removed.
		{name: "HEAD naming a removed generation is rewound", prepare: func(t *testing.T, repository *Repository, id snapshot.IncarnationID) {
			require.NoError(t, os.Remove(repository.manifestPath(id, 4)))
		}},
		// Generation 2 is retained as the committed parent, but HEAD must still
		// name the commit or the next publication is rejected.
		{name: "HEAD naming a retained older generation is moved forward", prepare: func(t *testing.T, repository *Repository, id snapshot.IncarnationID) {
			manifest, err := os.ReadFile(repository.manifestPath(id, 2))
			require.NoError(t, err)
			require.NoError(t, os.WriteFile(repository.headPath(id), marshalHead(2, sha256.Sum256(manifest)), 0o600))
		}},
		{name: "HEAD with a mismatched digest is rewritten", prepare: func(t *testing.T, repository *Repository, id snapshot.IncarnationID) {
			require.NoError(t, os.WriteFile(repository.headPath(id), marshalHead(3, snapshot.Digest{1}), 0o600))
		}},
		{name: "malformed HEAD is restored", prepare: func(t *testing.T, repository *Repository, id snapshot.IncarnationID) {
			require.NoError(t, os.WriteFile(repository.headPath(id), []byte("corrupt"), 0o600))
		}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			repository := newRepository(t, privateDir(t))
			publications := publishGarbageCollectionGenerations(t, repository, "work", 4)
			id := publications[0].IncarnationID
			committed := snapshot.CheckpointRef{Generation: 3, ManifestDigest: sha256.Sum256(publications[2].Manifest)}
			tt.prepare(t, repository, id)

			require.NoError(t, repository.CollectIncarnationGarbage(t.Context(), id, &committed))

			generation, digest, err := repository.readHead(id)
			require.NoError(t, err)
			require.Equal(t, committed.Generation, generation)
			require.Equal(t, snapshot.Digest(committed.ManifestDigest), digest)
			// The live session retries generation 4 against its committed parent.
			require.NoError(t, repository.Publish(t.Context(), publications[3]))
		})
	}
}

// real I/O: reads and writes real files in temp directories.
func TestCollectGarbageRejectsMalformedAuthorityWithoutMutation(t *testing.T) {
	for _, tt := range []struct {
		name   string
		mutate func(*testing.T, *Repository, snapshot.IncarnationID, snapshot.CheckpointRef) snapshot.CheckpointRef
	}{
		{
			name: "committed digest mismatch",
			mutate: func(_ *testing.T, _ *Repository, _ snapshot.IncarnationID, committed snapshot.CheckpointRef) snapshot.CheckpointRef {
				committed.ManifestDigest[0]++
				return committed
			},
		},
		{
			name: "committed manifest missing",
			mutate: func(t *testing.T, repository *Repository, id snapshot.IncarnationID, committed snapshot.CheckpointRef) snapshot.CheckpointRef {
				t.Helper()
				require.NoError(t, os.Remove(repository.manifestPath(id, committed.Generation)))
				return committed
			},
		},
		{
			name: "committed manifest corrupt",
			mutate: func(t *testing.T, repository *Repository, id snapshot.IncarnationID, committed snapshot.CheckpointRef) snapshot.CheckpointRef {
				t.Helper()
				require.NoError(t, os.WriteFile(repository.manifestPath(id, committed.Generation), []byte("corrupt"), 0o600))
				return committed
			},
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			repository := newRepository(t, privateDir(t))
			publications := publishGarbageCollectionGenerations(t, repository, "work", 3)
			id := publications[0].IncarnationID
			committed := snapshot.CheckpointRef{Generation: 3, ManifestDigest: sha256.Sum256(publications[2].Manifest)}
			committed = tt.mutate(t, repository, id, committed)
			before := snapshotRepositoryFiles(t, repository.dir)

			require.Error(t, collectAll(t.Context(), repository, map[snapshot.IncarnationID]snapshot.CheckpointRef{id: committed}))
			require.Equal(t, before, snapshotRepositoryFiles(t, repository.dir), "a malformed committed checkpoint must fail closed")
		})
	}
}

// real I/O: reads and writes real files in temp directories.
func TestCollectGarbage(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name            string
		committed       uint64
		known           bool
		wantGenerations []uint64
	}{
		{name: "incarnation without a record is removed whole"},
		{name: "committed checkpoint prunes forward orphan and keeps predecessor", committed: 3, known: true, wantGenerations: []uint64{2, 3}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			repository := newRepository(t, privateDir(t))
			publications := publishGarbageCollectionGenerations(t, repository, "work", 4)
			id := publications[0].IncarnationID
			keep := make(map[snapshot.IncarnationID]snapshot.CheckpointRef)
			if tt.known {
				publication := publications[tt.committed-1]
				keep[id] = snapshot.CheckpointRef{Generation: tt.committed, ManifestDigest: sha256.Sum256(publication.Manifest)}
			}

			require.NoError(t, collectAll(context.Background(), repository, keep))
			if !tt.known {
				_, err := os.Stat(repository.sessionPath(id))
				require.ErrorIs(t, err, os.ErrNotExist)
				return
			}
			require.Equal(t, tt.wantGenerations, garbageCollectionGenerations(t, repository, id))
			retainedObjects := make(map[snapshot.Digest]struct{})
			for _, publication := range publications[tt.committed-2 : tt.committed] {
				for _, object := range publication.Objects {
					retainedObjects[object.Digest] = struct{}{}
				}
			}
			for _, publication := range publications {
				for _, object := range publication.Objects {
					_, retained := retainedObjects[object.Digest]
					_, err := os.Stat(repository.objectPath(id, object.Digest))
					if retained {
						require.NoError(t, err)
					} else {
						require.ErrorIs(t, err, os.ErrNotExist)
					}
				}
			}
		})
	}
}

// real I/O: reads and writes real files in temp directories.
func TestCollectOrphanWithoutSessionsDirectory(t *testing.T) {
	t.Parallel()
	repository := newRepository(t, privateDir(t))
	require.NoError(t, os.Mkdir(repository.dir, 0o700))
	id := testIncarnationID("work")

	require.NoError(t, repository.DeleteIncarnation(t.Context(), id))
	require.NoError(t, repository.CollectIncarnationGarbage(t.Context(), id, nil))
}

func publishGarbageCollectionGenerations(t *testing.T, repository *Repository, name string, count uint64) []snapshot.Publication {
	t.Helper()
	publications := make([]snapshot.Publication, 0, count)
	for generation := uint64(1); generation <= count; generation++ {
		publication := repositoryPublicationAfter(t, repository, name, generation, []byte{byte(generation)})
		require.NoError(t, repository.Publish(context.Background(), publication))
		publications = append(publications, publication)
	}
	return publications
}

func garbageCollectionGenerations(t *testing.T, repository *Repository, id snapshot.IncarnationID) []uint64 {
	t.Helper()
	entries, err := os.ReadDir(filepath.Join(repository.sessionPath(id), repositoryGenerations))
	require.NoError(t, err)
	generations := make([]uint64, 0, len(entries))
	for _, entry := range entries {
		if generation, ok := parseGenerationFilename(entry.Name()); ok {
			generations = append(generations, generation)
		}
	}
	slices.Sort(generations)
	return generations
}
