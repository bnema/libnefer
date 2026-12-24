package vt_test

import (
	"bytes"
	"fmt"
	"math/rand/v2"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

// sequenceLimit is the size of the longest sequence that is not ignored, from
// its ESC to its terminator. Kitty commands have their own.
const sequenceLimit = 128 << 10

// sequence returns a sequence of size bytes.
func sequence(start, fill, end string, size int) []byte {
	body := strings.Repeat(fill, size/len(fill)+1)[:size-len(start)-len(end)]
	return []byte(start + body + end)
}

var sequenceKinds = []struct{ name, start, fill, end string }{
	{"OSC 52, BEL", "\x1b]52;c;", "A", "\a"},
	{"OSC 52, ST", "\x1b]52;c;", "A", "\x1b\\"},
	{"title", "\x1b]2;", "t", "\x1b\\"},
	{"notification", "\x1b]9;", "n", "\a"},
	{"DCS", "\x1bP", "d", "\x1b\\"},
	{"APC", "\x1b_a", "a", "\x1b\\"},
	{"PM", "\x1b^", "p", "\x1b\\"},
	{"SOS", "\x1bX", "s", "\x1b\\"},
	{"CSI", "\x1b[", "0", "2b"},
	// Nothing here ends the sequence.
	{"OSC, other bytes", "\x1b]2;", "[31m\x9c✜c]\r\n", "\x1b\\"},
	{"DCS, other bytes", "\x1bP", "\a[31m\x9c✜c]\r\n", "\x1b\\"},
	{"APC, other bytes", "\x1b_a", "\a_G\x9c✜c]\r\n", "\x1b\\"},
	{"CSI, other bytes", "\x1b[", "\x9c\x07;?1\r\n", "m"},
}

func TestOversizedSequenceIsIgnored(t *testing.T) {
	const after = "ok\x1b[2b"
	sizes := []int{sequenceLimit - 1, sequenceLimit, sequenceLimit + 1, sequenceLimit + 2, 5*sequenceLimit + 77}
	if raceEnabled {
		sizes = []int{sequenceLimit, sequenceLimit + 1}
	}
	for _, kind := range sequenceKinds {
		for _, size := range sizes {
			t.Run(fmt.Sprintf("%s, %d", kind.name, size), func(t *testing.T) {
				output := slices.Concat([]byte("x"), sequence(kind.start, kind.fill, kind.end, size), []byte(after))
				if size > sequenceLimit {
					want, _ := commandState([]byte("xok\x1b[2b"))
					got, _ := commandState(output)
					requireSameState(t, want, got, "only what surrounds it is left")
				}
				end := 1 + size
				cuts := []int{1, 2, 3, 4}
				for i := sequenceLimit - 2; i <= sequenceLimit+4; i++ {
					cuts = append(cuts, i)
				}
				for i := end - 3; i < len(output); i++ {
					cuts = append(cuts, i)
				}
				slices.Sort(cuts)
				requireCommandCuts(t, output, slices.Compact(cuts))
				before, last := commandState(output)
				reads := slices.Collect(slices.Chunk(output, 32<<10))
				gotBefore, gotLast := commandState(reads...)
				requireSameState(t, before, gotBefore, "in reads of 32 KiB")
				requireSameState(t, last, gotLast, "in reads of 32 KiB, then a resize and REP")
			})
		}
	}
}

func TestSequenceAtTheLimitIsApplied(t *testing.T) {
	for _, size := range []int{sequenceLimit, sequenceLimit + 1} {
		s := smallScreen()
		var clipboard []string
		s.OnClipboard = func(b64 string) { clipboard = append(clipboard, b64) }
		s.Write([]byte("\x1b]2;kept\a"))
		s.Write(sequence("\x1b]52;c;", "A", "\a", size))
		s.Write(sequence("\x1b]2;", "t", "\a", size))
		if size == sequenceLimit {
			require.Equal(t, []string{strings.Repeat("A", size-8)}, clipboard)
			require.Len(t, s.TerminalTitle(), size-5)
		} else {
			require.Empty(t, clipboard)
			require.Equal(t, "kept", s.TerminalTitle())
		}
	}
}

func TestOversizedSequenceThatNeverEnds(t *testing.T) {
	for _, kind := range sequenceKinds {
		t.Run(kind.name, func(t *testing.T) {
			output := append([]byte("x"), sequence(kind.start, kind.fill, "", sequenceLimit+50)...)
			// commandState ends with a resize, which leaves the sequence.
			requireCommandCuts(t, output, []int{1, 2, 3, sequenceLimit, sequenceLimit + 1, sequenceLimit + 2, sequenceLimit + 30})

			s := smallScreen()
			s.Write(output)
			s.Write([]byte("\x19\r\n123"))
			require.Equal(t, "x        ", rowText(s.RowCells(0)), "it goes on")
			require.Equal(t, 0, s.CursorRow())
			s.Write([]byte(kind.end))
			s.Write([]byte("\x1bcok"))
			require.Equal(t, "ok       ", rowText(s.RowCells(0)), "a reset after its end")
		})
	}
}

func TestOversizedSequencesInRandomReads(t *testing.T) {
	seeds := uint64(80)
	if raceEnabled {
		seeds = 10
	}
	for seed := range seeds {
		r := rand.New(rand.NewPCG(seed, 0xb16))
		var output []byte
		for range 3 {
			kind := sequenceKinds[r.IntN(len(sequenceKinds))]
			output = append(output, "é✜x\x1b[b"...)
			size := sequenceLimit - 4 + r.IntN(9)
			if r.IntN(2) == 0 { // several reads above the limit
				size = sequenceLimit + r.IntN(2*sequenceLimit)
			}
			output = append(output, sequence(kind.start, kind.fill, kind.end, size)...)
		}
		var parts [][]byte
		for rest := output; len(rest) > 0; {
			n := min(len(rest), 1+r.IntN(40<<10))
			parts = append(parts, rest[:n:n])
			rest = rest[n:]
		}
		before, after := commandState(output)
		gotBefore, gotAfter := commandState(parts...)
		requireSameState(t, before, gotBefore, "seed %d", seed)
		requireSameState(t, after, gotAfter, "seed %d, then a resize and REP", seed)
	}
}

func TestDiscardingDoesNotAllocate(t *testing.T) {
	for _, kind := range sequenceKinds {
		s := smallScreen()
		s.Write(sequence(kind.start, kind.fill, "", sequenceLimit+1))
		read := bytes.Repeat([]byte("7 0;"), 8<<10)
		if kind.start == "\x1b[" {
			read = bytes.Repeat([]byte("00;0"), 8<<10)
		}
		require.Zero(t, testing.AllocsPerRun(50, func() { s.Write(read) }), kind.name)
		require.Equal(t, 0, s.CursorCol(), kind.name)
	}
}
