package snapshot

import (
	"runtime"
	"strings"
	"testing"

	vt "bnema.dev/libnefer/vt"

	"github.com/stretchr/testify/require"
)

// savedPane returns a generation of one pane as a store loads it.
func savedPane(t *testing.T) (Generation, ManifestPane) {
	t.Helper()
	tm := newTerminal(100, 8)
	tm.write(30)
	var encoder Encoder
	build, m := generation(t, &encoder, CapturePane(tm.screen))
	encoded, err := MarshalManifest(m)
	require.NoError(t, err)
	g := Generation{IncarnationID: m.IncarnationID, Name: m.Name, Generation: m.Generation, Manifest: encoded, Objects: map[Digest][]byte{}}
	for _, object := range build.Objects(m) {
		g.Objects[object.Digest] = object.Data
	}
	return g, m.Tabs[0].Panes[0]
}

func TestOpenManifest(t *testing.T) {
	g, pane := savedPane(t)
	m, err := OpenManifest(g)
	require.NoError(t, err)
	require.Equal(t, pane, m.Tabs[0].Panes[0])

	for name, edit := range map[string]func(*Generation){
		"incarnation": func(g *Generation) { g.IncarnationID = IncarnationID{9} },
		"name":        func(g *Generation) { g.Name = "other" },
		"generation":  func(g *Generation) { g.Generation++ },
	} {
		other := g
		edit(&other)
		_, err := OpenManifest(other)
		require.EqualError(t, err, "snapshot: generation identity mismatch", name)
	}
	g.Manifest = g.Manifest[:8]
	_, err = OpenManifest(g)
	require.ErrorIs(t, err, ErrShortPayload)
}

func TestGenerationHistory(t *testing.T) {
	g, pane := savedPane(t)
	budget := MaxGenerationPayloadBytes
	history, err := g.History(pane, &budget)
	require.NoError(t, err)
	require.Len(t, history.Sealed, len(pane.Sealed))
	total := len(history.Tail) + len(history.Transcript)
	for i, ref := range pane.Sealed {
		_, payload, err := UnmarshalObject(g.Objects[ref.Digest])
		require.NoError(t, err)
		require.Equal(t, payload, history.Sealed[i])
		total += len(payload)
	}
	require.Equal(t, MaxGenerationPayloadBytes-total, budget)

	exact := total
	_, err = g.History(pane, &exact)
	require.NoError(t, err)
	// The budget is shared: what one call takes is gone for the next.
	_, err = g.History(pane, &exact)
	require.EqualError(t, err, "snapshot: generation payload too large")
}

// What is restored from a generation shows the lines of the captured screen.
func TestPaneRoundTrip(t *testing.T) {
	config := vt.HistoryConfig{MaxRows: 100, ChunkRows: 2}
	for name, screen := range map[string]*vt.Screen{
		"with history":    vt.NewScreenWithHistory(20, 2, config),
		"without history": vt.NewScreen(20, 2),
	} {
		t.Run(name, func(t *testing.T) {
			screen.Write([]byte("one\r\ntwo\r\nthree\r\nfour\r\nfive"))
			want := []string{"one", "two", "three", "four", "five"}
			if screen.History() == nil {
				want = want[3:]
			}
			var encoder Encoder
			build, m := generation(t, &encoder, CapturePane(screen))
			encoded, err := MarshalManifest(m)
			require.NoError(t, err)
			g := Generation{IncarnationID: m.IncarnationID, Name: m.Name, Generation: m.Generation, Manifest: encoded, Objects: map[Digest][]byte{}}
			for _, object := range build.Objects(m) {
				g.Objects[object.Digest] = object.Data
			}

			loaded, err := OpenManifest(g)
			require.NoError(t, err)
			budget := MaxGenerationPayloadBytes
			history, err := g.History(loaded.Tabs[0].Panes[0], &budget)
			require.NoError(t, err)
			restored, err := vt.NewScreenWithRecoveryTranscript(20, 2, config, history.Sealed, history.Tail, history.Transcript)
			require.NoError(t, err)

			view := restored.History().View()
			var lines []string
			for y := range view.Len() {
				var line []rune
				for _, cell := range view.Row(y) {
					line = append(line, cell.Rune)
				}
				lines = append(lines, strings.TrimRight(string(line), " \x00"))
			}
			require.Equal(t, want, lines)
		})
	}
}

// An object over the budget is refused from its declared length, before it is
// inflated.
func TestGenerationHistoryDoesNotInflateOverBudget(t *testing.T) {
	const size = 64 << 20
	object, err := MarshalObject(HistoryTail, make([]byte, size))
	require.NoError(t, err)
	g := Generation{Objects: map[Digest][]byte{object.Digest: object.Data}}
	pane := ManifestPane{Tail: ObjectRef{Kind: HistoryTail, Digest: object.Digest, Size: uint32(len(object.Data))}}
	budget := 10

	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)
	_, err = g.History(pane, &budget)
	runtime.ReadMemStats(&after)

	require.EqualError(t, err, "snapshot: generation payload too large")
	require.Equal(t, 10, budget)
	require.Less(t, after.TotalAlloc-before.TotalAlloc, uint64(size/64))
}

func TestGenerationHistoryRejects(t *testing.T) {
	for _, tc := range []struct {
		name string
		edit func(*Generation, *ManifestPane)
		want string
	}{
		{"kind of a reference", func(_ *Generation, p *ManifestPane) { p.Tail.Kind = HistoryChunk }, "snapshot: object kind mismatch"},
		{"missing object", func(g *Generation, p *ManifestPane) { delete(g.Objects, p.Transcript.Digest) }, "snapshot: missing object"},
		{"size", func(_ *Generation, p *ManifestPane) { p.Sealed[0].Size++ }, "snapshot: object size mismatch"},
		{"damaged object", func(g *Generation, p *ManifestPane) { g.Objects[p.Tail.Digest] = make([]byte, p.Tail.Size) }, "snapshot: invalid object"},
		{"kind of an object", func(g *Generation, p *ManifestPane) {
			g.Objects[p.Tail.Digest] = g.Objects[p.Transcript.Digest]
			p.Tail.Size = p.Transcript.Size
		}, "snapshot: invalid object"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			g, pane := savedPane(t)
			tc.edit(&g, &pane)
			budget := MaxGenerationPayloadBytes
			_, err := g.History(pane, &budget)
			require.EqualError(t, err, tc.want)
		})
	}
}
