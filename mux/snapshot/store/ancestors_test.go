package store

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
)

// A first publication may create several directories above the repository: the
// entry of the outermost one must be synced too.
//
// real I/O: reads and writes real files in temp directories.
func TestFirstPublishSyncsCreatedAncestors(t *testing.T) {
	t.Parallel()
	existing := t.TempDir()
	repo := newRepository(t, filepath.Join(existing, "state", "program", "private"))
	publication := repositoryPublication(t, "work", 1, []byte("one"))
	refuseSync(t, existing)

	require.ErrorIs(t, repo.Publish(t.Context(), publication), os.ErrPermission)

	_, err := os.Lstat(repo.headPath(publication.IncarnationID))
	require.ErrorIs(t, err, os.ErrNotExist)
}
