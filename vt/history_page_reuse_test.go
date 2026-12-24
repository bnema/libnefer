package vt

import (
	"fmt"
	"math/rand"
	"slices"
	"sync"
	"testing"

	renderer "bnema.dev/libnefer/vt/core"
	"github.com/stretchr/testify/require"
)

// reuseRow is a row whose cells depend on its number only.
func reuseRow(i int) []renderer.Cell {
	return styledRow(fmt.Sprintf("row %06d", i), i%7+1)
}

// sealsIntoOldFrame runs add, which appends one row, and reports whether it
// sealed a page into the frame of an evicted one: the spare, or the oldest page.
func sealsIntoOldFrame(h *History, add func()) bool {
	if len(h.chunks) == 0 {
		add()
		return false
	}
	spare, newest := h.spare, h.chunks[len(h.chunks)-1].page
	var oldest renderer.Frame
	if page := h.chunks[0].page; !page.viewed { // a reader may restore a viewed page
		oldest = page.frame
	}
	add()
	page := h.chunks[len(h.chunks)-1].page
	return page != newest && !page.viewed && (page.frame == spare || page.frame == oldest)
}

// appendCountingReuse appends rows [from, to), numbered as their IDs, and
// returns how many pages were written into the frame of an evicted one.
func appendCountingReuse(t testing.TB, h *History, from, to int) (reused int) {
	t.Helper()
	for i := from; i < to; i++ {
		if sealsIntoOldFrame(h, func() {
			require.NoError(t, h.AppendWithID(reuseRow(i), LineBound{End: 10}, RowID(i)))
		}) {
			reused++
		}
	}
	return reused
}

// chunkContent reads all that a kept chunk gives.
func chunkContent(t testing.TB, c *HistoryChunk) []byte {
	t.Helper()
	require.NoError(t, c.CheckInvariants())
	blob, err := MarshalHistoryChunk(c)
	require.NoError(t, err)
	return blob
}

func viewContent(t testing.TB, v HistoryView) []byte {
	t.Helper()
	for i := range v.ChunkCount() {
		require.NoError(t, v.Chunk(i).CheckInvariants())
	}
	blob, err := MarshalHistory(v)
	require.NoError(t, err)
	return blob
}

func fullHistory(t testing.TB) (h *History, next int) {
	t.Helper()
	h = NewHistory(HistoryConfig{MaxRows: 16, ChunkRows: 4})
	require.Positive(t, appendCountingReuse(t, h, 1, 43), "a full history reuses its pages")
	return h, 43 // two rows in the tail, two rows of the oldest page evicted
}

// Whatever leaves a History keeps its content while the pages of the History are
// evicted and used again.
func TestReusedPagesAreNeverShared(t *testing.T) {
	for _, tt := range []struct {
		name  string
		share func(t *testing.T, h *History) (read func() []byte)
	}{
		{"View", func(t *testing.T, h *History) func() []byte {
			v := h.View()
			return func() []byte { return viewContent(t, v) }
		}},
		{"View whose tail is sealed later", func(t *testing.T, h *History) func() []byte {
			v := h.View()
			tail := v.Chunk(v.ChunkCount() - 1)
			h.sealTail()
			require.Same(t, tail, h.chunks[len(h.chunks)-1], "the page of the view enters the history")
			return func() []byte { return chunkContent(t, tail) }
		}},
		{"SealAndView", func(t *testing.T, h *History) func() []byte {
			v := h.SealAndView()
			return func() []byte { return viewContent(t, v) }
		}},
		{"SnapshotView and its tail", func(t *testing.T, h *History) func() []byte {
			s := h.SnapshotView()
			return func() []byte {
				out := viewContent(t, s.Tail())
				for i := range s.ChunkCount() {
					out = append(out, chunkContent(t, s.Chunk(i))...)
				}
				return out
			}
		}},
		{"HistoryView.Chunk", func(t *testing.T, h *History) func() []byte {
			c := h.View().Chunk(1)
			return func() []byte { return chunkContent(t, c) }
		}},
		{"HistorySnapshotView.Chunk", func(t *testing.T, h *History) func() []byte {
			c := h.SnapshotView().Chunk(1)
			return func() []byte { return chunkContent(t, c) }
		}},
		{"chunk whose rows are evicted one by one", func(t *testing.T, h *History) func() []byte {
			page := h.chunks[0].page
			require.Same(t, h.chunks[0], h.privateHead)
			inPlace := h.View().Chunk(0) // advanced in place before
			appendCountingReuse(t, h, 43, 44)
			require.NotSame(t, inPlace, h.chunks[0])
			require.Same(t, page, h.chunks[0].page, "withoutFirstRow shares the page")
			return func() []byte { return chunkContent(t, inPlace) }
		}},
		{"compressed page", func(t *testing.T, h *History) func() []byte {
			v := h.View()
			compressed := 0
			for range 2 {
				n, err := h.CompressIdle(100)
				require.NoError(t, err)
				compressed += n
			}
			require.Positive(t, compressed)
			return func() []byte { return viewContent(t, v) }
		}},
		{"page restored by its reader", func(t *testing.T, h *History) func() []byte {
			for range 2 {
				_, err := h.CompressIdle(100)
				require.NoError(t, err)
			}
			v := h.View()
			require.NoError(t, v.Chunk(0).Restore())
			return func() []byte { return viewContent(t, v) }
		}},
		{"history restored from a snapshot", func(t *testing.T, h *History) func() []byte {
			sealed, tail, err := MarshalSealedHistory(h.SealAndView())
			require.NoError(t, err)
			restored, err := HistoryFromBlobs(HistoryConfig{MaxRows: 13, ChunkRows: 4}, sealed, tail)
			require.NoError(t, err)
			require.NotZero(t, restored.chunks[0].start, "a restored page can lose rows")
			v, s := restored.View(), h.View()
			require.Positive(t, appendCountingReuse(t, restored, 100, 200))
			return func() []byte { return append(viewContent(t, v), viewContent(t, s)...) }
		}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			h, _ := fullHistory(t)
			read := tt.share(t, h)
			before := read()
			next := int(h.NextRowID())
			require.Positive(t, appendCountingReuse(t, h, next, next+100))
			require.Equal(t, before, read())
			require.Equal(t, 16, h.Len())
			for i := range 16 {
				require.Equal(t, historyRowCanonical(reuseRow(next+84+i)), h.View().Row(i))
			}
		})
	}
	// The tail page of a view has fewer rows than a chunk. It comes back only for
	// a page of the same size, such as a later tail.
	t.Run("View whose short tail becomes a page", func(t *testing.T) {
		h := NewHistory(HistoryConfig{MaxRows: 8, ChunkRows: 4})
		appendCountingReuse(t, h, 1, 3)
		v := h.View()
		before := viewContent(t, v)
		require.NoError(t, h.SetLimits(HistoryConfig{MaxRows: 8, ChunkRows: 2}))
		require.Same(t, v.Chunk(0), h.chunks[0], "the page of the view enters the history")
		require.NoError(t, h.SetLimits(HistoryConfig{MaxRows: 8, ChunkRows: 4}))
		for i := 3; i < 15; i++ {
			appendCountingReuse(t, h, i, i+1)
			h.tailViewChunks()
		}
		require.Equal(t, before, viewContent(t, v))
	})
}

func historyRowCanonical(row []renderer.Cell) []renderer.Cell {
	for i := range row {
		row[i].Style = row[i].Style.Canonical()
	}
	return row
}

// Rows handed out by a view are copies: they outlive the pages too.
func TestRowsReadFromHistorySurvivePageReuse(t *testing.T) {
	h, next := fullHistory(t)
	v := h.View()
	rows := [][]renderer.Cell{v.Row(0)}
	require.NoError(t, v.Range(func(row []renderer.Cell) bool { rows = append(rows, row); return true }))
	copied := make([]renderer.Cell, 10)
	v.CopyRow(0, copied)
	rows = append(rows, copied)
	var before []string
	for _, row := range rows {
		before = append(before, rowText(row))
	}
	require.Positive(t, appendCountingReuse(t, h, next, next+100))
	for i, row := range rows {
		require.Equal(t, before[i], rowText(row))
	}
}

// A recovery transcript and the screen built from it do not share pages with
// the history that keeps scrolling.
func TestRecoveryTranscriptSurvivesPageReuse(t *testing.T) {
	config := HistoryConfig{MaxRows: 16, ChunkRows: 4}
	s := NewScreenWithHistory(10, 6, config)
	flood := func(s *Screen, from, to int) {
		for i := from; i < to; i++ {
			s.Write(fmt.Appendf(nil, "\x1b[3%dm%04d\r\n", i%8, i))
		}
	}
	flood(s, 0, 60)
	transcript := s.RecoveryTranscriptSnapshot()
	blob, err := transcript.Marshal()
	require.NoError(t, err)
	sealed, tail, err := MarshalSealedHistory(s.History().SealAndView())
	require.NoError(t, err)
	restored, err := NewScreenWithRecoveryTranscript(10, 6, config, sealed, tail, blob)
	require.NoError(t, err)
	view, snapshot := restored.History().View(), restored.Snapshot()
	content, rows := viewContent(t, view), snapshot.Row(0)
	flood(s, 60, 160)
	flood(restored, 60, 160)
	require.Equal(t, 16, restored.History().Len())
	again, err := transcript.Marshal()
	require.NoError(t, err)
	require.Equal(t, blob, again)
	require.Equal(t, content, viewContent(t, view))
	require.Equal(t, rows, snapshot.Row(0))
}

// Output cut at any place fills reused pages with the same history as whole
// lines. No view is taken before the end: it would keep the pages.
func TestCutOutputFillsReusedPagesAlike(t *testing.T) {
	line := func(i int) []byte {
		return fmt.Appendf(nil, "\x1b[3%dm%03d é日🙂 plain\x1b[m text\r\n", i%8, i)
	}
	flood := func(cut int) (*Screen, int) { // cut 0: byte by byte
		s, reused := NewScreenWithHistory(14, 3, HistoryConfig{MaxRows: 16, ChunkRows: 4}), 0
		for i := range 60 {
			out := line(i)
			parts := slices.Collect(slices.Chunk(out, 1))
			if cut > 0 {
				parts = [][]byte{out[:cut], out[cut:]}
			}
			for _, part := range parts {
				if sealsIntoOldFrame(s.History(), func() { s.Write(part) }) {
					reused++
				}
			}
			if i < 58 {
				s.ClearDamage()
			}
		}
		return s, reused
	}
	size := len(line(0))
	want, reused := flood(size)
	require.Positive(t, reused)
	for cut := range size {
		got, reused := flood(cut)
		require.Positive(t, reused, "cut at %d", cut)
		requireSameScreen(t, want, got, fmt.Sprintf("cut at %d", cut))
	}
}

// Random use of a History, with all its views kept, gives the rows of a plain
// list, and no view ever changes.
func TestRandomHistoryKeepsItsViews(t *testing.T) {
	payload, err := renderer.NewCellPayload("", "https://example.test")
	require.NoError(t, err)
	reused := 0
	for seed := range int64(10) {
		r := rand.New(rand.NewSource(seed))
		config := HistoryConfig{MaxRows: 5 + r.Intn(20), ChunkRows: 1 + r.Intn(6)}
		h := NewHistory(config)
		type kept struct {
			read    func() []byte
			content []byte
		}
		var views []kept
		keep := func(read func() []byte) { views = append(views, kept{read, read()}) }
		var rows [][]renderer.Cell
		width := 10
		for step := range 400 {
			switch op := r.Intn(40); op {
			case 0, 1:
				v := h.View()
				if op == 1 {
					v = h.SealAndView()
				}
				keep(func() []byte { return viewContent(t, v) })
			case 2:
				s := h.SnapshotView()
				keep(func() []byte {
					out := viewContent(t, s.Tail())
					for i := range s.ChunkCount() {
						out = append(out, chunkContent(t, s.Chunk(i))...)
					}
					return out
				})
			case 3, 4:
				_, err := h.CompressIdle(1 + r.Intn(4))
				require.NoError(t, err)
			case 5:
				config.MaxRows, config.ChunkRows = 5+r.Intn(20), 1+r.Intn(6)
				require.NoError(t, h.SetLimits(config))
			case 6:
				width = 8 + r.Intn(4)
			default:
				row := reuseRow(step)
				for len(row) < width {
					row = append(row, renderer.BlankCell())
				}
				row = row[:width]
				if r.Intn(10) == 0 {
					row[r.Intn(width)].Payload = payload
				}
				if len(h.chunks) == 0 {
					require.NoError(t, h.Append(row, LineBound{End: width}))
				} else if sealsIntoOldFrame(h, func() { require.NoError(t, h.Append(row, LineBound{End: width})) }) {
					reused++
				}
				rows = append(rows, historyRowCanonical(slices.Clone(row)))
			}
			rows = rows[max(0, len(rows)-config.MaxRows):]
			require.Equal(t, len(rows), h.Len(), "seed %d step %d", seed, step)
			// The pages are read here without a view, which would keep them.
			i := 0
			for _, c := range h.chunks {
				if !c.page.viewed && c.page.frame.Height != 0 {
					require.NoError(t, c.page.frame.CheckInvariants())
					for y := range c.count {
						require.Equal(t, rows[i+y], c.page.frame.Row(c.start+y), "seed %d step %d", seed, step)
					}
				}
				i += c.count
			}
		}
		for i, v := range views {
			require.Equal(t, v.content, v.read(), "seed %d view %d", seed, i)
		}
		require.Equal(t, historyChunksLogicalBytes(h.View().chunks), h.LogicalBytes())
		for i, row := range rows {
			require.Equal(t, row, h.View().Row(i), "seed %d row %d", seed, i)
		}
	}
	require.Positive(t, reused)
}

// The spare page is bounded, and an idle or disabled history has none.
func TestSparePageIsBounded(t *testing.T) {
	fill := func(t *testing.T, row func(i int) []renderer.Cell) *History {
		h := NewHistory(HistoryConfig{MaxRows: 10, ChunkRows: 4})
		for i := range 14 {
			cells := row(i)
			require.NoError(t, h.Append(cells, LineBound{End: len(cells)}))
		}
		return h
	}
	plain := func(int) []renderer.Cell { return historyRow("plain") }
	t.Run("kept", func(t *testing.T) {
		require.Equal(t, 4, fill(t, plain).spare.Height)
	})
	t.Run("released when idle", func(t *testing.T) {
		h := fill(t, plain)
		_, err := h.CompressIdle(0)
		require.NoError(t, err)
		require.Zero(t, h.spare)
	})
	t.Run("released when disabled", func(t *testing.T) {
		h := fill(t, plain)
		require.NoError(t, h.SetLimits(HistoryConfig{}))
		require.Zero(t, h.spare)
	})
	t.Run("too wide", func(t *testing.T) {
		require.Zero(t, fill(t, func(int) []renderer.Cell {
			return renderer.NewFrame(maxRetainedTailCells/4+1, 1).Row(0)
		}).spare)
	})
	t.Run("too many styles", func(t *testing.T) {
		require.Zero(t, fill(t, func(int) []renderer.Cell {
			row := renderer.NewFrame(maxRetainedStyleScratch+1, 1).Row(0)
			for x := range row {
				row[x].Style.Foreground = x
			}
			return row
		}).spare)
	})
	t.Run("payload", func(t *testing.T) {
		payload, err := renderer.NewCellPayload("", "https://example.test")
		require.NoError(t, err)
		require.Zero(t, fill(t, func(int) []renderer.Cell {
			row := historyRow("link")
			row[0].Payload = payload
			return row
		}).spare)
	})
}

// One lock guards the History, as in a terminal: a program prints, a timer
// compresses, and readers take views under the lock but read them outside it.
func TestPageReuseWithConcurrentReaders(t *testing.T) {
	var mu sync.Mutex
	h := NewHistory(HistoryConfig{MaxRows: 16, ChunkRows: 4})
	next := 1
	burst := func() int {
		mu.Lock()
		defer mu.Unlock()
		// More rows than the history holds: some pages are born and evicted
		// without view.
		reused := appendCountingReuse(t, h, next, next+50)
		next += 50
		return reused
	}
	require.Positive(t, burst())

	checkRow := func(id RowID, row []renderer.Cell) {
		if got, want := rowText(row), rowText(reuseRow(int(id))); got != want {
			t.Errorf("row %d reads %q", id, got)
		}
	}
	var wg sync.WaitGroup
	for range 2 {
		wg.Go(func() { // copy mode
			for range 60 {
				mu.Lock()
				v := h.View()
				mu.Unlock()
				for i := range v.ChunkCount() {
					if err := v.Chunk(i).Restore(); err != nil {
						t.Error(err)
					}
				}
				for i := range v.Len() {
					checkRow(v.RowID(i), v.Row(i))
				}
			}
		})
		wg.Go(func() { // persistence
			for range 60 {
				mu.Lock()
				s := h.SnapshotView()
				mu.Unlock()
				for i := range s.ChunkCount() {
					blob, err := MarshalHistoryChunk(s.Chunk(i))
					if err != nil {
						t.Error(err)
						return
					}
					v, err := UnmarshalHistory(blob)
					if err != nil {
						t.Error(err)
						return
					}
					for y := range v.Len() {
						checkRow(v.RowID(y), v.Row(y))
					}
				}
			}
		})
	}
	wg.Go(func() { // idle maintenance
		for range 200 {
			mu.Lock()
			_, err := h.CompressIdle(2)
			mu.Unlock()
			if err != nil {
				t.Error(err)
			}
		}
	})
	readers := make(chan struct{})
	go func() { wg.Wait(); close(readers) }()
	for reading := true; reading; {
		require.Positive(t, burst())
		select {
		case <-readers:
			reading = false
		default:
		}
	}
}
