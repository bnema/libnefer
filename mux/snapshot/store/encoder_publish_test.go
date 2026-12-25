package store

import (
	"testing"

	"bnema.dev/libnefer/mux/layout"
	"bnema.dev/libnefer/mux/snapshot"
	vt "bnema.dev/libnefer/vt"

	"github.com/stretchr/testify/require"
)

// encodedPublication builds the next publication of one pane with encoder.
func encodedPublication(t *testing.T, encoder *snapshot.Encoder, screen *vt.Screen, id snapshot.IncarnationID, previous *snapshot.Publication) (*snapshot.Build, snapshot.Manifest, snapshot.Publication) {
	t.Helper()
	build := encoder.Begin(id)
	pane := snapshot.ManifestPane{ID: "p"}
	require.NoError(t, build.Pane(&pane, snapshot.CapturePane(screen)))
	m := snapshot.Manifest{Generation: 1, IncarnationID: id, Name: "work", Tabs: []snapshot.ManifestTab{{
		Cols: 20, Rows: 2, Tree: layout.NewTree("p"), Panes: []snapshot.ManifestPane{pane},
	}}}
	if previous != nil {
		m.Generation = previous.Generation + 1
		m.ParentCheckpoint = &snapshot.CheckpointRef{Generation: previous.Generation, ManifestDigest: snapshot.ManifestDigest(previous.Manifest)}
	}
	encoded, err := snapshot.MarshalManifest(m)
	require.NoError(t, err)
	return build, m, snapshot.Publication{IncarnationID: id, Name: m.Name, Generation: m.Generation, ParentCheckpoint: m.ParentCheckpoint, Manifest: encoded, Objects: build.Objects(m)}
}

func testScreen(lines string) *vt.Screen {
	screen := vt.NewScreenWithHistory(20, 2, vt.HistoryConfig{MaxRows: 100, ChunkRows: 2})
	screen.Write([]byte(lines))
	return screen
}

// An Encoder that changes incarnation supplies everything again.
//
// real I/O: reads and writes real files in temp directories.
func TestEncoderOfAnotherIncarnationSuppliesEverything(t *testing.T) {
	t.Parallel()
	repo := newRepository(t, privateDir(t))
	screen := testScreen("1\r\n2\r\n3\r\n4\r\n5\r\n6")
	var encoder snapshot.Encoder
	build, m, publication := encodedPublication(t, &encoder, screen, snapshot.IncarnationID{1}, nil)
	require.NoError(t, repo.Publish(t.Context(), publication))
	build.Commit(m)

	_, _, other := encodedPublication(t, &encoder, screen, snapshot.IncarnationID{2}, nil)

	require.Len(t, other.Objects, len(publication.Objects))
	require.NoError(t, repo.Publish(t.Context(), other))
}
