package kv

import (
	"os"
	"slices"
	"testing"

	"github.com/stretchr/testify/require"
)

// goldenFile pins the on-disk format: files already written must keep opening
// unchanged.
var goldenFile = slices.Concat(
	[]byte{'V', 'E', 'V', 'K', 0, 3, 0, 0, 0, 5}, // magic, version, entry count
	// Each entry: key length, key, value length, value.
	[]byte{0, 0, 0, 0}, []byte{0, 0, 0, 9, 'e', 'm', 'p', 't', 'y', ' ', 'k', 'e', 'y'},
	[]byte{0, 0, 0, 2, 0x00, 0xff}, []byte{0, 0, 0, 5, 0xde, 0xad, 0x00, 0xbe, 0xef},
	[]byte{0, 0, 0, 5, 'a', 'l', 'p', 'h', 'a'}, []byte{0, 0, 0, 3, 'o', 'n', 'e'},
	[]byte{0, 0, 0, 4, 'b', 'e', 't', 'a'}, []byte{0, 0, 0, 3, 't', 'w', 'o'},
	[]byte{0, 0, 0, 5, 'e', 'm', 'p', 't', 'y'}, []byte{0, 0, 0, 0},
	[]byte{0xe4, 0x25, 0x66, 0xeb}, // CRC-32 (IEEE) of all the above
)

// real I/O: rewrites goldenFile in a temp directory.
func TestGoldenFileRewritesByteIdentical(t *testing.T) {
	t.Parallel()
	entries := []struct{ key, value []byte }{
		{key: []byte(""), value: []byte("empty key")},
		{key: []byte{0x00, 0xff}, value: []byte{0xde, 0xad, 0x00, 0xbe, 0xef}},
		{key: []byte("alpha"), value: []byte("one")},
		{key: []byte("beta"), value: []byte("two")},
		{key: []byte("empty"), value: nil},
	}
	path := privateStorePath(t)
	require.NoError(t, os.WriteFile(path, goldenFile, 0o600))

	store, err := Open(path)
	require.NoError(t, err)
	t.Cleanup(func() { _ = store.Close() })
	i := 0
	store.Range(func(k, v []byte) bool {
		require.Less(t, i, len(entries))
		require.Equal(t, string(entries[i].key), string(k))
		require.Equal(t, string(entries[i].value), string(v))
		i++
		return true
	})
	require.Equal(t, len(entries), i)

	before, err := os.Stat(path)
	require.NoError(t, err)
	for _, entry := range entries {
		require.NoError(t, store.Set(entry.key, entry.value))
	}
	require.NoError(t, store.Sync())
	after, err := os.Stat(path)
	require.NoError(t, err)
	require.False(t, os.SameFile(before, after), "Sync did not rewrite the file")
	got, err := os.ReadFile(path)
	require.NoError(t, err)
	require.Equal(t, goldenFile, got)
}
