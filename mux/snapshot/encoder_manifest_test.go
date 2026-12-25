package snapshot

import (
	"testing"

	"bnema.dev/libnefer/mux/layout"
	vt "bnema.dev/libnefer/vt"

	"github.com/stretchr/testify/require"
)

// encodeTabs encodes two tabs of two panes each.
func encodeTabs(t *testing.T, encoder *Encoder, captures [4]PaneCapture) (*Build, Manifest) {
	t.Helper()
	build := encoder.Begin(IncarnationID{1})
	m := Manifest{Generation: 1, IncarnationID: IncarnationID{1}, Name: "work"}
	for tab := range 2 {
		out := ManifestTab{Cols: 20, Rows: 4, Tree: layout.NewTree("a")}
		for i, id := range []layout.PaneID{"a", "b"} {
			pane := ManifestPane{ID: id}
			require.NoError(t, build.Pane(&pane, captures[2*tab+i]))
			out.Panes = append(out.Panes, pane)
		}
		m.Tabs = append(m.Tabs, out)
	}
	return build, m
}

func digests(objects []Object) []Digest {
	var out []Digest
	for _, object := range objects {
		out = append(out, object.Digest)
	}
	return out
}

func TestEncoderCoversEveryPaneOfEveryTab(t *testing.T) {
	var terms [4]*terminal
	var captures [4]PaneCapture
	for i := range terms {
		terms[i] = newTerminal(100, 8)
		terms[i].lines = 100 * i // distinct content, hence distinct objects
		terms[i].write(20)
		captures[i] = CapturePane(terms[i].screen)
	}
	var encoder Encoder
	build, m := encodeTabs(t, &encoder, captures)
	var all, mutable []Digest
	for _, tab := range m.Tabs {
		for _, pane := range tab.Panes {
			require.NotEmpty(t, pane.Sealed)
			for _, ref := range pane.Sealed {
				all = append(all, ref.Digest)
			}
			all = append(all, pane.Tail.Digest, pane.Transcript.Digest)
			mutable = append(mutable, pane.Tail.Digest, pane.Transcript.Digest)
		}
	}
	require.Equal(t, all, digests(build.Objects(m)))
	build.Commit(m)

	second, m := encodeTabs(t, &encoder, captures)

	require.Equal(t, mutable, digests(second.Objects(m)))
}

// A Commit replaces what the Encoder remembers.
func TestCommitForgetsPanesNoLongerInTheManifest(t *testing.T) {
	a, b := newTerminal(100, 8), newTerminal(100, 8)
	b.lines = 100
	a.write(20)
	b.write(20)
	var encoder Encoder
	capturedA := CapturePane(a.screen)
	for _, captured := range []PaneCapture{capturedA, CapturePane(b.screen)} {
		build, m := generation(t, &encoder, captured)
		build.Commit(m)
	}

	build, m := generation(t, &encoder, capturedA)

	sealed := len(m.Tabs[0].Panes[0].Sealed)
	require.Positive(t, sealed)
	require.Len(t, build.Objects(m), sealed+2)
}

func TestCommittedBuildSuppliesNothing(t *testing.T) {
	tm := newTerminal(100, 8)
	tm.write(20)
	var encoder Encoder
	build, m := generation(t, &encoder, CapturePane(tm.screen))
	require.NotEmpty(t, build.Objects(m))

	build.Commit(m)

	require.Empty(t, build.Objects(m))
}

// The sealed history encodes, then the tail is too large for a history blob.
func TestFailedPaneIsUnchanged(t *testing.T) {
	screen := vt.NewScreenWithHistory(20, 2, vt.HistoryConfig{MaxRows: 10_000, ChunkRows: 256})
	tm := &terminal{screen: screen}
	tm.write(257)
	screen.Resize(8000, 2)
	tm.write(250)
	captured := CapturePane(screen)
	require.Positive(t, captured.History.ChunkCount())
	_, err := vt.MarshalHistoryTail(captured.History)
	require.Error(t, err)
	old := ObjectRef{Kind: HistoryChunk, Digest: Digest{1}, Size: 1}
	pane := ManifestPane{ID: "p", Cwd: "/x", Sealed: []ObjectRef{old}, Tail: old, Transcript: old}
	before := pane
	before.Sealed = []ObjectRef{old}

	var encoder Encoder
	require.ErrorContains(t, encoder.Begin(IncarnationID{1}).Pane(&pane, captured), "history tail")

	require.Equal(t, before, pane)
}
