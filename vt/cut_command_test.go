package vt_test

import (
	"bytes"
	"fmt"
	"math/rand/v2"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	vt "bnema.dev/libnefer/vt"
	"bnema.dev/libnefer/vt/protocol/kittygraphics"
)

// commandState writes parts to a new screen, and returns what they did,
// graphics, replies and callbacks included. The second state shows what is left of an
// unfinished sequence: a resize drops it, then REP and text follow.
func commandState(parts ...[]byte) (before, after screenState) {
	s := smallScreen()
	s.SetGeometry(vt.Geometry{Cols: 9, Rows: 3, PixelWidth: 90, PixelHeight: 60})
	var calls []string
	s.OnResponse = func(b []byte) { calls = append(calls, "reply "+string(b)) }
	s.OnClipboard = func(b64 string) { calls = append(calls, fmt.Sprintf("clipboard %d %.9s", len(b64), b64)) }
	s.OnNotify = func(title, body string) { calls = append(calls, fmt.Sprintf("notify %d %d", len(title), len(body))) }
	s.OnProgress = func(errored bool) { calls = append(calls, fmt.Sprintf("progress %t", errored)) }
	s.OnBell = func() { calls = append(calls, "bell") }
	state := func() screenState {
		state := stateOf(s)
		state.screen += fmt.Sprintf(" calls=%q", calls)
		if g := s.GraphicsSnapshot(); g != nil {
			state.screen += fmt.Sprintf(" graphics=%d %+v", g.Generation(), g.Usage())
			for _, p := range g.Placements() {
				state.screen += fmt.Sprintf(" %+v", p.Spec())
			}
		}
		return state
	}
	writeAll(s, parts...)
	before = state()
	s.Resize(10, 3)
	s.Write([]byte("\x1b[2b!"))
	return before, state()
}

func requireCommandCuts(t *testing.T, output []byte, cuts []int) {
	t.Helper()
	brief := func(b []byte) string {
		if len(b) > 80 {
			return fmt.Sprintf("%q...%q", b[:30], b[len(b)-30:])
		}
		return fmt.Sprintf("%q", b)
	}
	before, after := commandState(output)
	check := func(how string, parts ...[]byte) {
		gotBefore, gotAfter := commandState(parts...)
		requireSameState(t, before, gotBefore, "%s", how)
		requireSameState(t, after, gotAfter, "%s, then a resize and REP", how)
	}
	var all [][]byte // cut at each place of cuts at once
	last := 0
	for _, i := range cuts {
		check(brief(output[:i])+" | "+brief(output[i:]), output[:i:i], output[i:])
		all = append(all, output[last:i:i])
		last = i
	}
	check(brief(output)+" cut everywhere", append(all, output[last:])...)
}

func everyPlace(output []byte) (cuts []int) {
	for i := range output {
		cuts = append(cuts, i)
	}
	return cuts
}

func TestCommandCutBetweenWrites(t *testing.T) {
	const image = "\x1b_Ga=T,f=32,s=1,v=1,i=1;AAAAAA==\x1b\\"
	for _, tt := range []struct{ name, output string }{
		{"Kitty", "x" + image + "ok"},
		{"Kitty, C1 terminator", "x\x1b_Ga=q,i=1;AAAA\x9cok"},
		{"Kitty, then REP", "x" + image + "\x1b[2by\x1b[2b"},
		{"Kitty, refused", "x\x1b_Ga=T,f=32,s=1,v=1;!!!\x1b\\\x1b[2bok"},
		{"Kitty, in chunks", "x\x1b_Ga=T,f=32,s=1,v=1,i=1,m=1;AAAA\x1b\\\x1b[by\x1b_Gm=0;AA==\x1b\\\x1b[bok"},
		{"Kitty, empty", "x\x1b_G\x1b\\\x1b[bok\x1b_G\x9cz"},
		{"Kitty, escapes inside", "x\x1b_Ga=q\x1b\x1b[31m\x1b\x1b\\\x1b[bok"},
		{"Kitty, unfinished", "x\x1b_Ga=T,f=32"},
		{"Kitty, unfinished, then text and REP", "x\x1b_Ga=T,f=32 text\x1b[2b"},
		{"Kitty, unfinished terminator", "x\x1b_Ga=q\x1b"},
		{"APC", "x\x1b_hello\x1b\\\x1b[2bok\x1b[2b"},
		{"APC with bytes of the C1 terminator", "\x1b_X✔✜Y\x1b\\ok"},
		{"APC that names G later", "x\x1b_ G✜\x1b\\ok"},
		{"APC, empty", "x\x1b_\x1b\\ok"},
		{"APC, unfinished", "x\x1b_hello\x1b[2b"},
		{"introducer alone", "x\x1b_"},
		{"escape alone", "x\x1b"},
		{"other strings, unfinished", "x\x1b]0;title"},
		{"DCS, unfinished", "x\x1bPq\x1b[b"},
		{"CSI, unfinished", "x\x1b[3"},
		{"REP itself", "x\x1b[3b"},
		{"charset, unfinished", "x\x1b("},
	} {
		t.Run(tt.name, func(t *testing.T) { requireCommandCuts(t, []byte(tt.output), everyPlace([]byte(tt.output))) })
	}
}

func TestCommandCutAcrossRandomOutput(t *testing.T) {
	parts := []string{"\x1b", "_", "G", "\\", "\x1b_G", "\x1b_", "\x1b\\", "\x9c", "x", "✜", "é", "\x1b[2b", "\x1b[b", "a=q,i=1;", "a=T,f=32,s=1,v=1;AAAAAA==", "\r\n", "\x1b]0;t\a", "\x1b]52;c;aGk=", "\x1bP", "\x1b(", "\x1b[3", "\x18", "\x1a", "\x1bc", "\xe2"}
	seeds := uint64(400)
	if raceEnabled {
		seeds = 60
	}
	for seed := range seeds {
		r := rand.New(rand.NewPCG(seed, 0xa9c))
		var output []byte
		for range 14 {
			output = append(output, parts[r.IntN(len(parts))]...)
		}
		requireCommandCuts(t, output, everyPlace(output))
	}
}

func TestOversizedKittyCommandCutBetweenWrites(t *testing.T) {
	if testing.Short() {
		t.Skip("large commands skipped in -short mode")
	}
	const limit = int(kittygraphics.DefaultMaxAPCBytes) + 5
	start := []byte("x\x1b_Ga=t,f=32,i=1;")
	for _, tt := range []struct {
		name string
		size int // of the command, terminator included
		end  string
	}{
		{"largest", limit, "\x1b\\\x1b[2bok"},
		{"one more", limit + 1, "\x1b\\\x1b[2bok"},
		{"one more, C1 terminator", limit + 1, "\x9c\x1b[2bok"},
		{"discarded", limit + 20, "\x1b\\\x1b[2bok\x1b[b"},
		{"discarded, escapes at the end", limit + 20, "\x1b\x1b\x1b\\ok"},
		{"discarded, unfinished terminator", limit + 20, "\x1b"},
		{"discarded, unfinished", limit + 20, ""},
	} {
		t.Run(tt.name, func(t *testing.T) {
			if raceEnabled && tt.name != "discarded" {
				t.Skip("one large command under -race")
			}
			terminator := len(tt.end)
			if i := max(strings.IndexByte(tt.end, '\\'), strings.IndexByte(tt.end, 0x9c)); i >= 0 {
				terminator = i + 1
			}
			body := tt.size + 1 - len(start) - terminator
			output := slices.Concat(start, bytes.Repeat([]byte("A"), body), []byte(tt.end))
			var cuts []int
			for i := range output[:6] {
				cuts = append(cuts, i)
			}
			for i := limit - 3; i < len(output); i++ { // the command starts at 1
				cuts = append(cuts, i)
			}
			if raceEnabled { // in the start, at the limit, in the terminator
				cuts = []int{2, limit + 1, limit + 20}
			}
			require.Less(t, len(cuts), 60)
			requireCommandCuts(t, output, cuts)
		})
	}
}

// A resize drops an unfinished sequence. REP repeats a character that directly
// precedes it, so only a sequence that could still be REP leaves it possible.
func TestUnfinishedSequenceEndsRepetition(t *testing.T) {
	for _, command := range []string{"\x1b_Ga=T", "\x1b_text", "\x1b_", "\x1b]0;title", "\x1bPq", "\x1b("} {
		s := smallScreen()
		s.Write([]byte("x" + command))
		s.Resize(10, 3)
		s.Write([]byte("\x1b[2b!"))
		require.Equal(t, "x!", rowText(s.RowCells(0))[:2], "%q", command)
	}
}

func TestEscapeThenAPCIsNotKitty(t *testing.T) {
	s := smallScreen()
	writeAll(s, []byte("\x1b"), []byte("_X✔✜Y\x1b\\ok"))
	require.Equal(t, "ok       ", rowText(s.RowCells(0)))
}
