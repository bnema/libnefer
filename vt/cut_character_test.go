package vt_test

import (
	"fmt"
	"math/rand/v2"
	"slices"
	"testing"
	"unicode/utf8"

	"github.com/stretchr/testify/require"

	vt "bnema.dev/libnefer/vt"
	core "bnema.dev/libnefer/vt/core"
)

// screenState is all that the way output is cut into writes must not change.
type screenState struct {
	screen  string
	cells   [][]core.Cell
	bounds  []vt.LineBound
	ids     []vt.RowID
	damage  []core.Damage
	history [][]core.Cell
}

func stateOf(s *vt.Screen) screenState {
	state := screenState{
		screen: fmt.Sprintf("%d,%d %q alt=%t", s.CursorCol(), s.CursorRow(), s.TerminalTitle(), s.AltScreenActive()),
		bounds: s.LineBounds(), ids: s.RowIDs(), damage: slices.Clone(s.Damage()),
	}
	for y := range s.Rows() {
		state.cells = append(state.cells, s.RowCells(y))
	}
	if h := s.History(); h != nil {
		v := h.View()
		for i := range v.Len() {
			state.history = append(state.history, v.Row(i))
			state.bounds, state.ids = append(state.bounds, v.Bound(i)), append(state.ids, v.RowID(i))
		}
	}
	return state
}

func requireSameState(t *testing.T, want, got screenState, format string, args ...any) {
	t.Helper()
	same := want.screen == got.screen && slices.Equal(want.bounds, got.bounds) && slices.Equal(want.ids, got.ids) &&
		slices.Equal(want.damage, got.damage) && slices.EqualFunc(want.cells, got.cells, slices.Equal) &&
		slices.EqualFunc(want.history, got.history, slices.Equal)
	if !same {
		require.Equalf(t, want, got, format, args...)
		t.Fatalf(format, args...)
	}
}

func writeAll(s *vt.Screen, parts ...[]byte) *vt.Screen {
	for _, p := range parts {
		s.Write(p)
	}
	return s
}

func splitBytes(b []byte) [][]byte { return slices.Collect(slices.Chunk(b, 1)) }

func randomSplit(r *rand.Rand, b []byte) (parts [][]byte) {
	for len(b) > 0 {
		n := 1 + r.IntN(min(len(b), 9))
		parts = append(parts, b[:n:n])
		b = b[n:]
	}
	return parts
}

func requireCutsDoNotMatter(t *testing.T, open func() *vt.Screen, output []byte) {
	t.Helper()
	requireCutsAt(t, open, output, func(int) bool { return true })
}

func requireCutsAt(t *testing.T, open func() *vt.Screen, output []byte, at func(i int) bool) {
	t.Helper()
	want := stateOf(writeAll(open(), output))
	for i := range len(output) {
		if !at(i) {
			continue
		}
		requireSameState(t, want, stateOf(writeAll(open(), output[:i:i], output[i:])), "%q | %q", output[:i], output[i:])
	}
	requireSameState(t, want, stateOf(writeAll(open(), splitBytes(output)...)), "%q byte by byte", output)
}

func smallScreen() *vt.Screen {
	return vt.NewScreenWithHistory(9, 3, vt.HistoryConfig{MaxRows: 20, MaxBytes: 1 << 20})
}

func TestCharacterCutBetweenWrites(t *testing.T) {
	for _, tt := range []struct{ name, output string }{
		{"characters of every length", "aé日🙂b\r\nœuvre à Noël\r\n日本語 한국어\r\n👍🏽 e\u0301\r\n┌─┐│ñ│└─┘"},
		{"styles and cursor", "\x1b[31mé\x1b[1;32m日\x1b[m🙂\x1b[2;3Hà"},
		{"OSC", "a\x1b]2;été 日本 🙂\aé\x1b]0;à\x1b\\b"},
		{"DCS, APC and Kitty", "é\x1bPé日\x1b\\日\x1b_é日\x1b\\🙂\x1b_Ga=q,i=1;é\x1b\\à"},
		{"alternate screen", "é\x1b[?1049h日🙂\x1b[?1049là"},
		{"reset", "é\xe6\x97\x1bc日\xe6\x1bcà"},
		{"repeat", "é\x1b[3b日\xe6\x1b[2bà"},
		{"never finished", "a\xc3b\xe6\x97c\xf0\x9f\x99d\xc3\x1b[31me\xe6\x1b]2;t\xe6\a\xe6\r\nf\xe6\xe6\x97\xa5\xf0\x9f"},
		{"never a character", "a\xff\x80\xc0\xaf\xed\xa0\x80\xf5b\xe0\x80c\xf4\x90d"},
	} {
		t.Run(tt.name, func(t *testing.T) { requireCutsDoNotMatter(t, smallScreen, []byte(tt.output)) })
	}
}

func TestCharacterCutAcrossRandomOutput(t *testing.T) {
	parts := []string{"é", "日", "🙂", "e\u0301", "abc", "\r\n", "\x1b[31m", "\x1b[H", "\x1b[2J", "\x1b[K", "\x1b[2@", "\x1b[?1049h", "\x1b[?1049l", "\x1b]2;é日\a", "\x1b7", "\x1b8", "\x1bM", "\t"}
	for seed := range uint64(60) {
		r := rand.New(rand.NewPCG(seed, 0xc07))
		var output []byte
		for range 25 {
			if r.IntN(4) == 0 {
				output = append(output, byte(r.IntN(256)))
			} else {
				output = append(output, parts[r.IntN(len(parts))]...)
			}
		}
		requireCutsDoNotMatter(t, smallScreen, output)
	}
}

// TestOracleOutputCutAnywhere runs the output of the differential oracle through
// screens that get it whole, cut at random and byte by byte. Each write is also
// cut once at each place inside a character, and the first one at every place.
func TestOracleOutputCutAnywhere(t *testing.T) {
	if testing.Short() {
		t.Skip("oracle output skipped in -short mode")
	}
	for i := range oracleScenarios {
		t.Run(fmt.Sprintf("%02d", i), func(t *testing.T) {
			if raceEnabled && i%6 != 0 {
				t.Skip("reduced oracle under -race")
			}
			t.Parallel()
			sc := oracleScenarioFor(i)
			open := func() *vt.Screen {
				if sc.history == nil {
					return vt.NewScreen(sc.cols, sc.rows)
				}
				return vt.NewScreenWithHistory(sc.cols, sc.rows, *sc.history)
			}
			o := &oracleRun{t: t, sc: sc, r: rand.New(rand.NewPCG(sc.seed, 0xdecaf))}
			whole, cut, single := open(), open(), open()
			for step := range oracleSteps {
				output := o.genChunk()
				requireCutsAt(t, open, output, func(i int) bool { return step == 0 || !utf8.RuneStart(output[i]) })
				whole.Write(output)
				writeAll(cut, randomSplit(o.r, output)...)
				writeAll(single, splitBytes(output)...)
				if step%oracleCheckEvery == oracleCheckEvery-1 {
					want := stateOf(whole)
					requireSameState(t, want, stateOf(cut), "step %d", step)
					requireSameState(t, want, stateOf(single), "step %d", step)
				}
				for _, s := range []*vt.Screen{whole, cut, single} {
					s.ClearDamage()
				}
			}
		})
	}
}

func TestResizeKeepsACutCharacter(t *testing.T) {
	s := smallScreen()
	s.Write([]byte("a\xe6\x97"))
	s.Resize(12, 4)
	s.Write([]byte("\xa5b"))
	require.Equal(t, "a日b       ", rowText(s.RowCells(0))[:len("a日b       ")])

	s = smallScreen()
	s.SetGeometry(vt.Geometry{Cols: 9, Rows: 3, PixelWidth: 90, PixelHeight: 60})
	s.Write([]byte("a\xc3"))
	s.SetGeometry(vt.Geometry{Cols: 9, Rows: 3, PixelWidth: 180, PixelHeight: 120})
	s.Write([]byte("\xa9"))
	require.Equal(t, 'é', s.Cell(1, 0).Rune)

	s.Write([]byte("\x1b[3"))
	s.Resize(8, 3)
	s.Write([]byte("1m"))
	require.Equal(t, "aé1m", rowText(s.RowCells(0))[:len("aé1m")], "an unfinished sequence is still dropped")
}

func TestCutCharacterIsNotInSnapshots(t *testing.T) {
	config := vt.HistoryConfig{MaxRows: 20, MaxBytes: 1 << 20}
	s := vt.NewScreenWithHistory(9, 3, config)
	s.Write([]byte("a\xe6\x97"))
	require.Equal(t, core.BlankCell(), s.Snapshot().Cell(1, 0))
	transcript, err := s.RecoveryTranscriptSnapshot().Marshal()
	require.NoError(t, err)
	tail, err := vt.MarshalHistoryTail(s.History().SnapshotView())
	require.NoError(t, err)
	restored, err := vt.NewScreenWithRecoveryTranscript(9, 3, config, nil, tail, transcript)
	require.NoError(t, err)
	restored.Write([]byte("\xa5b"))
	require.Equal(t, 'b', restored.Cell(0, 0).Rune, "the rest of a lost character is ignored")
	s.Write([]byte("\xa5"))
	require.Equal(t, '日', s.Cell(1, 0).Rune, "a snapshot changes nothing")
}

func TestCutCharacterDoesNotAllocate(t *testing.T) {
	s := vt.NewScreen(20, 3)
	first, last := []byte("\rét\xe6\x97"), []byte("\xa5 b")
	writeAll(s, first, last)
	require.Zero(t, testing.AllocsPerRun(100, func() {
		s.Write(first)
		s.Write(last)
		s.ClearDamage()
	}))
}
