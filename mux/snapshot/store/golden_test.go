package store

import (
	"io/fs"
	"os"
	"path/filepath"
	"testing"

	"bnema.dev/libnefer/mux/layout"
	"bnema.dev/libnefer/mux/snapshot"
	"bnema.dev/libnefer/vt"
	"github.com/stretchr/testify/require"
)

// testdata/golden-repository holds two generations of one incarnation, with
// synthetic content. It pins the on-disk format: repositories already written
// must keep loading.
var goldenID = snapshot.IncarnationID{0x5a, 1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12, 13, 14, 0xa5}

// copyGolden copies the golden repository to a private directory: a checkout
// does not keep the permissions a repository requires.
func copyGolden(t *testing.T) (string, map[string][]byte) {
	t.Helper()
	source := os.DirFS("testdata/golden-repository")
	dir := privateDir(t)
	files := make(map[string][]byte)
	require.NoError(t, fs.WalkDir(source, ".", func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		target := filepath.Join(dir, path)
		if entry.IsDir() {
			return os.Mkdir(target, 0o700)
		}
		data, err := fs.ReadFile(source, path)
		if err != nil {
			return err
		}
		files[path] = data
		return os.WriteFile(target, data, 0o600)
	}))
	return dir, files
}

// loadGolden loads both generations, newest last.
func loadGolden(t *testing.T, repo *Repository) []snapshot.Generation {
	t.Helper()
	number, digest, err := repo.readHead(goldenID)
	require.NoError(t, err)
	require.Equal(t, uint64(2), number)
	second, err := repo.LoadCheckpoint(t.Context(), goldenID, "demo", snapshot.CheckpointRef{Generation: number, ManifestDigest: digest})
	require.NoError(t, err)
	require.NotNil(t, second.ParentCheckpoint)
	first, err := repo.LoadCheckpoint(t.Context(), goldenID, "demo", *second.ParentCheckpoint)
	require.NoError(t, err)
	require.Nil(t, first.ParentCheckpoint)
	return []snapshot.Generation{first, second}
}

func historyText(t *testing.T, repo *Repository, ref snapshot.ObjectRef) []string {
	t.Helper()
	data, err := repo.readBounded(repo.objectPath(goldenID, ref.Digest))
	require.NoError(t, err)
	_, payload, err := snapshot.UnmarshalObject(data)
	require.NoError(t, err)
	view, err := vt.UnmarshalHistory(payload)
	require.NoError(t, err)
	var lines []string
	for y := range view.Len() {
		var line []rune
		for _, cell := range view.Row(y) {
			line = append(line, cell.Rune)
		}
		lines = append(lines, string(line))
	}
	return lines
}

// real I/O: loads a copy of the golden repository.
func TestGoldenRepositoryLoads(t *testing.T) {
	t.Parallel()
	dir, _ := copyGolden(t)
	repo := newRepository(t, dir)
	generations := loadGolden(t, repo)

	manifest, err := snapshot.UnmarshalManifest(generations[1].Manifest)
	require.NoError(t, err)
	require.Equal(t, "demo", manifest.Name)
	require.Equal(t, uint64(1700000000), manifest.CreatedAt)
	require.Equal(t, uint16(1), manifest.Active)
	require.Len(t, manifest.Tabs, 2)

	root := manifest.Tabs[0].Tree.Root
	require.Equal(t, layout.Split, root.Kind)
	require.Equal(t, layout.Vertical, root.Dir)
	require.Equal(t, 2.0, root.Children[0].Weight)
	require.Equal(t, layout.Stack, root.Children[1].Kind)
	require.Equal(t, layout.PaneID("logs"), root.Children[1].Expanded)

	editor := manifest.Tabs[0].Panes[0]
	require.Equal(t, "/srv/demo/editor", editor.Cwd)
	require.Equal(t, &snapshot.Process{Argv: []string{"editor", "notes.txt"}, Strategy: "exact"}, editor.Process)
	require.Equal(t, "session-0001", manifest.Tabs[0].Panes[2].Process.Opts.AgentSessionID)
	require.Len(t, editor.Sealed, 2)
	require.Equal(t, []string{"alpha line 1", "alpha line 2", "alpha line 3", "alpha line 4"}, historyText(t, repo, editor.Sealed[0]))
	require.Equal(t, []string{"generation 2"}, historyText(t, repo, editor.Tail))
	require.Equal(t, []string{"$ editor", "generation 2"}, historyText(t, repo, editor.Transcript))
}

// real I/O: reads a copy of the golden repository. Compressed bytes depend on
// the Go version (compress/zlib changed between 1.26 and 1.27), so objects are
// compared by their decoded payload.
func TestGoldenRepositoryReencodes(t *testing.T) {
	t.Parallel()
	_, files := copyGolden(t)
	counts := make(map[string]int)
	for path, data := range files {
		switch {
		case filepath.Base(path) == repositoryHead:
			counts["head"]++
			require.Len(t, data, 44)
			var digest snapshot.Digest
			copy(digest[:], data[12:])
			require.Equal(t, data, marshalHead(2, digest), path)
		case filepath.Ext(path) == ".manifest":
			counts["manifest"]++
			manifest, err := snapshot.UnmarshalManifest(data)
			require.NoError(t, err, path)
			encoded, err := snapshot.MarshalManifest(manifest)
			require.NoError(t, err, path)
			require.Equal(t, data, encoded, path)
		default:
			counts["object"]++
			kind, payload, err := snapshot.UnmarshalObject(data)
			require.NoError(t, err, path)
			object, err := snapshot.MarshalObject(kind, payload)
			require.NoError(t, err, path)
			gotKind, gotPayload, err := snapshot.UnmarshalObject(object.Data)
			require.NoError(t, err, path)
			require.Equal(t, kind, gotKind, path)
			require.Equal(t, payload, gotPayload, path)
		}
	}
	require.Equal(t, map[string]int{"head": 1, "manifest": 2, "object": 12}, counts)
}

// real I/O: publishes to a copy of the golden repository.
func TestGoldenRepositoryAcceptsNextGeneration(t *testing.T) {
	t.Parallel()
	dir, files := copyGolden(t)
	repo := newRepository(t, dir)
	current := loadGolden(t, repo)[1]
	manifest, err := snapshot.UnmarshalManifest(current.Manifest)
	require.NoError(t, err)

	parent := &snapshot.CheckpointRef{Generation: 2, ManifestDigest: snapshot.ManifestDigest(current.Manifest)}
	tail, err := snapshot.MarshalObject(snapshot.HistoryTail, canonicalHistoryBlob(t, "generation 3"))
	require.NoError(t, err)
	manifest.Generation, manifest.ParentCheckpoint = 3, parent
	manifest.Tabs[0].Panes[0].Tail = snapshot.ObjectRef{Kind: snapshot.HistoryTail, Digest: tail.Digest, Size: uint32(len(tail.Data))}
	encoded, err := snapshot.MarshalManifest(manifest)
	require.NoError(t, err)
	require.NoError(t, repo.Publish(t.Context(), snapshot.Publication{
		IncarnationID: goldenID, Name: "demo", Generation: 3, ParentCheckpoint: parent,
		Manifest: encoded, Objects: []snapshot.Object{tail},
	}))

	next, err := repo.LoadCheckpoint(t.Context(), goldenID, "demo", snapshot.CheckpointRef{Generation: 3, ManifestDigest: snapshot.ManifestDigest(encoded)})
	require.NoError(t, err)
	require.Equal(t, encoded, next.Manifest)
	for path, data := range files {
		if filepath.Base(path) == repositoryHead {
			continue
		}
		got, err := os.ReadFile(filepath.Join(dir, path))
		require.NoError(t, err)
		require.Equal(t, data, got, path)
	}
}
