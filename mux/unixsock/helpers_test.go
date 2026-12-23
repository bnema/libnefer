package unixsock_test

import (
	"os"
	"testing"

	"github.com/stretchr/testify/require"
)

// shortRoot returns a temporary directory short enough for socket paths to fit
// the AF_UNIX pathname limit, unlike t.TempDir.
func shortRoot(t *testing.T) string {
	t.Helper()
	root, err := os.MkdirTemp("/tmp", "u")
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, os.RemoveAll(root)) })
	return root
}
