package store

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"testing"

	"bnema.dev/libnefer/mux/layout"
	"bnema.dev/libnefer/mux/snapshot"
	"github.com/stretchr/testify/require"
)

// These tests pin the on-disk format: repositories already written must keep
// loading.
var goldenID = snapshot.IncarnationID{0x5a, 1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12, 13, 14, 0xa5}

const (
	goldenHead      = "0f50dba9247f2fc389b65214114e83b6d50eb00f94ad0bfbe0131db2197c8dcd"
	goldenManifest1 = "3f17e7c2643fd3b5b880e3684e9586d22883cb24112db8b597390d534727cb2c"
	goldenManifest2 = "cdf0cd87ee9f30ed226dedd1c3c9108d40e229feaea606152bc9267e93abeede"
)

// goldenObject is one history object: its rows, the SHA-256 of its decoded
// payload, and the file name and size the pinned manifests refer to it by.
// Compressed bytes depend on the Go version, so the pinned manifests cannot
// take those two from the objects written here.
type goldenObject struct {
	kind    snapshot.ObjectKind
	lines   []string
	payload string
	file    string
	size    uint32
}

var goldenObjects = map[string]goldenObject{
	"sealed1": {
		kind: snapshot.HistoryChunk, lines: []string{"alpha line 1", "alpha line 2", "alpha line 3", "alpha line 4"},
		payload: "d6a0cdd8850a1f1d513996d3004b48a261bf7002483747ff2732cd8a1d1f0a9f",
		file:    "36e0729f50dbc24d25dbec3056d1f2482f63904546e56d3fc80f393aee5f8060", size: 123,
	},
	"sealed2": {
		kind: snapshot.HistoryChunk, lines: []string{"alpha line 5", "alpha line 6", "alpha line 7", "alpha line 8"},
		payload: "b8a37243f40116493f616dc4bd5e0b50ba061bafd8a2cd3ce743855dfcf2cc20",
		file:    "505ca45f841282afe1177d21fc296e013ebe844c4743524478f7bac876b569e2", size: 122,
	},
	"editorTail1": {
		kind: snapshot.HistoryTail, lines: []string{"generation 1"},
		payload: "53f796fd26a06ea99f085a6f4dea64d7f25dbaf0371e6313d0152a2b4889c8c9",
		file:    "c164466857aa690cb3eb48124aebb409aa9f73575c07627a0c86d25102906b31", size: 92,
	},
	"editorScreen1": {
		kind: snapshot.RecoveryTranscript, lines: []string{"$ editor", "generation 1"},
		payload: "8c8f7330c5162679ccda7539b1cd41aa9a6b38065f1f5dfd41e9831828c742d7",
		file:    "9ce6f0f98a31d4e5e40ea818bae1ded0d01cb5091530a09c5019bc95a1a1c969", size: 126,
	},
	"editorTail2": {
		kind: snapshot.HistoryTail, lines: []string{"generation 2"},
		payload: "9660442540854114fd534aea4b249a592f55de3dda54fedc66ca70bbf1c6ca76",
		file:    "b7c2e79d46a233c1ec25556d7aa2fc77a04c426b696bc816451aa927519680a3", size: 92,
	},
	"editorScreen2": {
		kind: snapshot.RecoveryTranscript, lines: []string{"$ editor", "generation 2"},
		payload: "77fad8c095f2eb5e9954b4d536de336aaa015ad15c4d01b523b4583c92a620a0",
		file:    "620912cdf8c75bc38ba945a3e74f36044db756849e84533814b4e92901ee9ed4", size: 126,
	},
	"shellTail": {
		kind: snapshot.HistoryTail, lines: []string{"ready"},
		payload: "829b823c10ade3b173678bd759902f18c213c9c06a8463a27b65e9ee1e504980",
		file:    "436e8ec93b6c0b5da7ba86952d8a25be917d97ea57a799459d6249717db5c9f3", size: 76,
	},
	"shellScreen": {
		kind: snapshot.RecoveryTranscript, lines: []string{"$ shell", "ready"},
		payload: "b631f78db4cfa534cab345a91a37c99674db37ae8f68dea2c5539c2ea2669315",
		file:    "13e473776e6a5ea139b180d5a712c9d07af27cd28a909acdf947fa8d1aab1f5e", size: 108,
	},
	"logsTail": {
		kind: snapshot.HistoryTail, lines: []string{"waiting"},
		payload: "9d4338076969ceb1aad36afe7ad27422ec8f82efc979b5f70741e0f2bcb2b827",
		file:    "661719d5aa8786bd8b4911875bed5cf3289794b8a441fe4a5b457055477ae67e", size: 79,
	},
	"logsScreen": {
		kind: snapshot.RecoveryTranscript, lines: []string{"$ logs", "waiting"},
		payload: "c363b0154ab981fe3d46c7f5991797264bc68a383958c7f91d0edc8e50d602e0",
		file:    "02779905ec3e221e955839b83eb349e74800c2deac45d17c0cc0b09568359624", size: 110,
	},
	"singleTail": {
		kind: snapshot.HistoryTail, lines: []string{"second tab"},
		payload: "ba5ce72770352d50f99f276f173665f6317dfc261042c026c8d9923582e5c191",
		file:    "18a810b32771e7c3347ce26b8cf3d5369e5f55bec50e720e188ed9e14813b0d5", size: 88,
	},
	"singleScreen": {
		kind: snapshot.RecoveryTranscript, lines: []string{"$ single", "second tab"},
		payload: "cadf63db3f2b701d98149fcdd8cd5f5dcdbdeb327ec4e16f72326ae0c8b91a20",
		file:    "8e27eacb3b53e992b071bb1362229843d1f65b2c50e6122bfea79411d6dedc3b", size: 121,
	},
}

func goldenDigest(t *testing.T, text string) snapshot.Digest {
	t.Helper()
	var digest snapshot.Digest
	raw, err := hex.DecodeString(text)
	require.NoError(t, err)
	require.Len(t, raw, len(digest))
	copy(digest[:], raw)
	return digest
}

func sha256Hex(data []byte) string { return fmt.Sprintf("%x", sha256.Sum256(data)) }

// goldenManifest is generation 1, or generation 2 when it has a parent.
func goldenManifest(parent *snapshot.CheckpointRef, refs map[string]snapshot.ObjectRef) snapshot.Manifest {
	generation, sealed := uint64(1), []snapshot.ObjectRef{refs["sealed1"]}
	tail, screen := refs["editorTail1"], refs["editorScreen1"]
	if parent != nil {
		generation, sealed = 2, append(sealed, refs["sealed2"])
		tail, screen = refs["editorTail2"], refs["editorScreen2"]
	}
	pane := func(id string, tail, screen snapshot.ObjectRef, process *snapshot.Process) snapshot.ManifestPane {
		return snapshot.ManifestPane{
			ID: layout.PaneID(id), StableID: "stable-" + id, Cwd: "/srv/demo/" + id,
			Sealed: []snapshot.ObjectRef{}, Tail: tail, Transcript: screen, Process: process,
		}
	}
	editor := pane("editor", tail, screen, &snapshot.Process{Argv: []string{"editor", "notes.txt"}, Strategy: "exact"})
	editor.Sealed = sealed
	leaf := layout.NewLeaf("editor")
	leaf.Weight = 2
	return snapshot.Manifest{
		Generation: generation, IncarnationID: goldenID, ParentCheckpoint: parent,
		Name: "demo", CreatedAt: 1700000000, Active: 1,
		Tabs: []snapshot.ManifestTab{{
			StableID: "tab-one", Cols: 120, Rows: 40, NextPaneID: 4, Focus: "editor",
			Tree: &layout.Tree{Focus: "editor", Root: &layout.Node{
				Kind: layout.Split, Dir: layout.Vertical,
				Children: []*layout.Node{leaf, {
					Kind: layout.Stack, Expanded: "logs", Weight: 1,
					Children: []*layout.Node{layout.NewLeaf("shell"), layout.NewLeaf("logs")},
				}},
			}},
			Panes: []snapshot.ManifestPane{
				editor,
				pane("shell", refs["shellTail"], refs["shellScreen"], nil),
				pane("logs", refs["logsTail"], refs["logsScreen"], &snapshot.Process{
					Argv: []string{"agent"}, Strategy: "resume",
					Opts: snapshot.ProcessOpts{AgentSessionID: "session-0001"},
				}),
			},
		}, {
			StableID: "tab-two", Cols: 80, Rows: 24, NextPaneID: 2, Focus: "single",
			Tree:  layout.NewTree("single"),
			Panes: []snapshot.ManifestPane{pane("single", refs["singleTail"], refs["singleScreen"], nil)},
		}},
	}
}

// The manifests and HEAD of two generations, byte for byte.
func TestGoldenManifestsAndHead(t *testing.T) {
	t.Parallel()
	refs := make(map[string]snapshot.ObjectRef)
	for name, object := range goldenObjects {
		refs[name] = snapshot.ObjectRef{Kind: object.kind, Digest: goldenDigest(t, object.file), Size: object.size}
	}
	var parent *snapshot.CheckpointRef
	for i, want := range []string{goldenManifest1, goldenManifest2} {
		manifest := goldenManifest(parent, refs)
		data, err := snapshot.MarshalManifest(manifest)
		require.NoError(t, err)
		require.Equal(t, want, sha256Hex(data), "generation %d", i+1)
		decoded, err := snapshot.UnmarshalManifest(data)
		require.NoError(t, err)
		require.Equal(t, manifest, decoded)
		parent = &snapshot.CheckpointRef{Generation: uint64(i + 1), ManifestDigest: snapshot.ManifestDigest(data)}
	}
	require.Equal(t, goldenHead, sha256Hex(marshalHead(2, parent.ManifestDigest)))
}

// real I/O: publishes the two generations and reads the files of the repository.
func TestGoldenRepositoryFiles(t *testing.T) {
	t.Parallel()
	dir := privateDir(t)
	repo := newRepository(t, dir)
	objects := make(map[string]snapshot.Object)
	refs := make(map[string]snapshot.ObjectRef)
	for name, golden := range goldenObjects {
		object, err := snapshot.MarshalObject(golden.kind, canonicalHistoryBlob(t, golden.lines...))
		require.NoError(t, err)
		objects[name] = object
		refs[name] = snapshot.ObjectRef{Kind: golden.kind, Digest: object.Digest, Size: uint32(len(object.Data))}
	}

	session := "sessions/5a0102030405060708090a0b0c0d0ea5/"
	var parent *snapshot.CheckpointRef
	want := make(map[string][]byte)
	for generation := uint64(1); generation <= 2; generation++ {
		manifest := goldenManifest(parent, refs)
		data, err := snapshot.MarshalManifest(manifest)
		require.NoError(t, err)
		var supplied []snapshot.Object
		for name, object := range objects {
			// Each generation supplies what it adds.
			added := name == "sealed2" || name == "editorTail2" || name == "editorScreen2"
			if added == (generation == 2) {
				supplied = append(supplied, object)
			}
		}
		require.NoError(t, repo.Publish(t.Context(), snapshot.Publication{
			IncarnationID: goldenID, Name: "demo", Generation: generation, ParentCheckpoint: parent,
			Manifest: data, Objects: supplied,
		}))
		want[fmt.Sprintf("%sgenerations/%020d.manifest", session, generation)] = data
		parent = &snapshot.CheckpointRef{Generation: generation, ManifestDigest: snapshot.ManifestDigest(data)}
	}
	want[session+"HEAD"] = marshalHead(2, parent.ManifestDigest)
	for name, object := range objects {
		digest := hex.EncodeToString(object.Digest[:])
		want[session+"objects/"+digest[:2]+"/"+digest] = object.Data
		_, payload, err := snapshot.UnmarshalObject(object.Data)
		require.NoError(t, err)
		require.Equal(t, goldenObjects[name].payload, sha256Hex(payload), name)
	}

	got := make(map[string][]byte)
	require.NoError(t, fs.WalkDir(os.DirFS(dir), ".", func(path string, entry fs.DirEntry, err error) error {
		if err != nil || entry.IsDir() {
			return err
		}
		got[path], err = os.ReadFile(filepath.Join(dir, path))
		return err
	}))
	require.Equal(t, want, got)
}
