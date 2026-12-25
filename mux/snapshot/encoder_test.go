package snapshot

import (
	"crypto/sha256"
	"fmt"
	"runtime"
	"sync"
	"testing"
	"weak"

	"bnema.dev/libnefer/mux/layout"
	vt "bnema.dev/libnefer/vt"

	"github.com/stretchr/testify/require"
)

// terminal is a small screen with a bounded history, fed numbered lines.
type terminal struct {
	screen *vt.Screen
	lines  int
}

func newTerminal(rows, chunkRows int) *terminal {
	return &terminal{screen: vt.NewScreenWithHistory(20, 4, vt.HistoryConfig{MaxRows: rows, ChunkRows: chunkRows})}
}

func (tm *terminal) write(lines int) {
	for range lines {
		tm.lines++
		tm.screen.Write(fmt.Appendf(nil, "\x1b[3%dmline\x1b[0m %03d\r\n", tm.lines%7+1, tm.lines))
	}
}

func (tm *terminal) compress(t testing.TB) {
	t.Helper()
	// A page is compressed on the second visit that finds it unread.
	_, err := tm.screen.History().CompressIdle(1000)
	require.NoError(t, err)
	compressed, err := tm.screen.History().CompressIdle(1000)
	require.NoError(t, err)
	require.Positive(t, compressed)
}

// generation encodes one pane and returns its manifest, without committing.
func generation(t testing.TB, encoder *Encoder, c PaneCapture) (*Build, Manifest) {
	t.Helper()
	build := encoder.Begin(IncarnationID{1})
	pane := ManifestPane{ID: "p"}
	require.NoError(t, build.Pane(&pane, c))
	return build, Manifest{Generation: 1, IncarnationID: IncarnationID{1}, Name: "work", Tabs: []ManifestTab{{
		Cols: 20, Rows: 4, Tree: layout.NewTree("p"), Panes: []ManifestPane{pane},
	}}}
}

// describe lists what a generation references, in manifest order, by payload:
// compressed bytes depend on the Go version. "+" marks a supplied object.
func describe(t *testing.T, objects []Object, m Manifest, known map[Digest]string) []string {
	t.Helper()
	supplied := make(map[Digest]bool)
	var order []Digest
	for _, object := range objects {
		_, payload, err := UnmarshalObject(object.Data)
		require.NoError(t, err)
		known[object.Digest] = fmt.Sprintf("%x", sha256.Sum256(payload))[:16]
		supplied[object.Digest] = true
		order = append(order, object.Digest)
	}
	pane := m.Tabs[0].Panes[0]
	refs := append(append([]ObjectRef(nil), pane.Sealed...), pane.Tail, pane.Transcript)
	var out []string
	var referenced []Digest
	for _, ref := range refs {
		mark := "="
		if supplied[ref.Digest] {
			mark = "+"
			referenced = append(referenced, ref.Digest)
		}
		out = append(out, fmt.Sprintf("%s%d:%s", mark, ref.Kind, known[ref.Digest]))
	}
	require.Equal(t, referenced, order, "supplied objects follow the manifest")
	return out
}

// Three generations, with chunks sealed, trimmed, evicted and compressed in
// between. The payloads and references are those vev saved for these screens.
func TestEncoderGoldenGenerations(t *testing.T) {
	tm := newTerminal(40, 8)
	var encoder Encoder
	known := make(map[Digest]string)
	for i, step := range []struct {
		lines    int
		compress bool
		want     []string
	}{
		{lines: 30, want: []string{
			"+1:bb08db1c28e39044",
			"+1:238e7256c36088b3",
			"+1:bcf94c8791702dc1",
			"+2:c49cfa873749ef71",
			"+3:612c6cd9cddb0ebe",
		}},
		{lines: 20, compress: true, want: []string{
			"+1:298caf8c556453cd",
			"=1:238e7256c36088b3",
			"=1:bcf94c8791702dc1",
			"+1:f41dad567d41b2fe",
			"+1:9285b38593645efb",
			"+2:173a61f05eb6519d",
			"+3:8d38c4b6ea178d70",
		}},
		{lines: 30, compress: true, want: []string{
			"+1:089852a12f4e3849",
			"+1:5e5b017cc758bd39",
			"+1:4ffee841a546c9e3",
			"+1:b1608b8a279bb7c0",
			"+1:26d048a43dbdaf6d",
			"+2:31cd907768d48ceb",
			"+3:5db5b17ad388d5be",
		}},
	} {
		tm.write(step.lines)
		if step.compress {
			tm.compress(t)
		}
		build, m := generation(t, &encoder, CapturePane(tm.screen))
		got := describe(t, build.Objects(m), m, known)
		build.Commit(m)
		require.Equal(t, step.want, got, "generation %d", i+1)
	}
}

func TestCaptureIsIndependentOfTheScreen(t *testing.T) {
	tm := newTerminal(40, 8)
	tm.write(30)
	captured := CapturePane(tm.screen)
	var encoder Encoder
	_, before := generation(t, &encoder, captured)

	tm.write(100)
	_, after := generation(t, &encoder, captured)

	require.Equal(t, before, after)
}

func TestEncoderSuppliesOnlyWhatIsNew(t *testing.T) {
	tm := newTerminal(10_000, 64)
	tm.write(1000)
	var encoder Encoder
	first, m := generation(t, &encoder, CapturePane(tm.screen))
	sealed := len(m.Tabs[0].Panes[0].Sealed)
	require.Len(t, first.Objects(m), sealed+2)
	first.Commit(m)

	tm.compress(t)
	tm.write(100)
	second, m := generation(t, &encoder, CapturePane(tm.screen))

	added := len(m.Tabs[0].Panes[0].Sealed) - sealed
	require.Positive(t, added)
	require.Len(t, second.Objects(m), added+2)
}

func TestAbandonedBuildLeavesEncoderUnchanged(t *testing.T) {
	tm := newTerminal(100, 8)
	tm.write(30)
	var encoder Encoder
	captured := CapturePane(tm.screen)
	failed, m := generation(t, &encoder, captured)
	want := failed.Objects(m)

	retry, m := generation(t, &encoder, captured)

	require.Equal(t, want, retry.Objects(m))
}

// Builds are independent: each one omits what was committed when it began, and
// the last Commit is what the next one omits.
func TestTwoBuildsAtOnce(t *testing.T) {
	tm := newTerminal(100, 8)
	tm.write(20)
	older := CapturePane(tm.screen)
	tm.write(20)
	newer := CapturePane(tm.screen)
	var encoder Encoder
	a, am := generation(t, &encoder, older)
	b, bm := generation(t, &encoder, newer)

	a.Commit(am)
	require.Len(t, b.Objects(bm), len(bm.Tabs[0].Panes[0].Sealed)+2)
	b.Commit(bm)
	next, m := generation(t, &encoder, newer)

	require.Len(t, next.Objects(m), 2)
}

// Captures are encoded while the terminal goes on, and Builds of one Encoder
// run on several goroutines.
func TestEncodeWhileTheTerminalRuns(t *testing.T) {
	tm := newTerminal(200, 8)
	var encoder Encoder
	var encoding sync.WaitGroup
	for range 8 {
		tm.write(40)
		tm.compress(t)
		captured := CapturePane(tm.screen)
		encoding.Go(func() {
			build := encoder.Begin(IncarnationID{1})
			pane := ManifestPane{ID: "p"}
			if err := build.Pane(&pane, captured); err != nil {
				t.Error(err)
				return
			}
			build.Commit(Manifest{IncarnationID: IncarnationID{1}, Tabs: []ManifestTab{{Panes: []ManifestPane{pane}}}})
		})
	}
	encoding.Wait()
}

// A pane added to a Build and left out of the manifest is neither supplied nor
// remembered.
func TestBuildFollowsItsManifest(t *testing.T) {
	kept, closed := newTerminal(100, 8), newTerminal(100, 8)
	kept.write(20)
	closed.lines = 500
	closed.write(20)
	var encoder Encoder
	build, m := generation(t, &encoder, CapturePane(kept.screen))
	want := build.Objects(m)
	other := ManifestPane{ID: "closed"}
	closedCapture := CapturePane(closed.screen)
	require.NoError(t, build.Pane(&other, closedCapture))

	require.Equal(t, want, build.Objects(m))
	build.Commit(m)
	again := encoder.Begin(IncarnationID{1})
	require.NoError(t, again.Pane(&other, closedCapture))
	m.Tabs[0].Panes = []ManifestPane{other}
	require.Len(t, again.Objects(m), len(other.Sealed)+2)
}

func TestEncoderDoesNotKeepChunksAlive(t *testing.T) {
	tm := newTerminal(100, 8)
	tm.write(30)
	var encoder Encoder
	chunk := func() weak.Pointer[vt.HistoryChunk] {
		captured := CapturePane(tm.screen)
		build, m := generation(t, &encoder, captured)
		build.Commit(m)
		return weak.Make(captured.History.Chunk(0))
	}()
	require.NotNil(t, chunk.Value())

	tm.screen.Write([]byte("\x1b[3J")) // the history is emptied
	runtime.GC()

	require.Nil(t, chunk.Value())
	runtime.KeepAlive(&encoder)
}

func BenchmarkPane10kLines(b *testing.B) {
	tm := &terminal{screen: vt.NewScreenWithHistory(80, 24, vt.HistoryConfig{MaxRows: 10_000, ChunkRows: 256})}
	tm.write(10_100)
	b.Run("capture", func(b *testing.B) {
		b.ReportAllocs()
		for b.Loop() {
			CapturePane(tm.screen)
		}
	})
	first := CapturePane(tm.screen)
	b.Run("first generation", func(b *testing.B) {
		b.ReportAllocs()
		for b.Loop() {
			var encoder Encoder
			build, m := generation(b, &encoder, first)
			build.Objects(m)
		}
	})
	var encoder Encoder
	build, m := generation(b, &encoder, first)
	build.Commit(m)
	tm.write(100)
	second := CapturePane(tm.screen)
	b.Run("second generation", func(b *testing.B) {
		b.ReportAllocs()
		var objects, size int
		for b.Loop() {
			build, m := generation(b, &encoder, second)
			supplied := build.Objects(m)
			objects, size = len(supplied), 0
			for _, object := range supplied {
				size += len(object.Data)
			}
		}
		b.ReportMetric(float64(objects), "objects")
		b.ReportMetric(float64(size), "object-bytes")
	})
}
