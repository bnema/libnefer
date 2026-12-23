package vt

import (
	"fmt"
	"math/rand/v2"
	"testing"

	"github.com/stretchr/testify/require"
)

// Resize and history rely on a row's extent covering all of its text.
func TestLineExtentCoversText(t *testing.T) {
	ops := []string{
		"a", "word", "界", "漢字かな", " ", "\r\n", "\r", "\b", "\t", "\x1b[3@", "\x1b[2P", "\x1b[4X",
		"\x1b[4h", "\x1b[4l", "\x1b[K", "\x1b[1K", "\x1b[J", "\x1b[L", "\x1b[M", "\x1b[S", "\x1bM",
		"\x1b[?7l", "\x1b[?7h", "\x1b[41m", "\x1b[m", "\x1b[1;1H", "\x1b[2;5H", "\x1b[3;12H", "\x1b[2;4r", "\x1b[r",
	}
	for seed := range uint64(500) {
		r := rand.New(rand.NewPCG(seed, 0xe87e47))
		s := NewScreen(12, 5)
		var output string
		for range 80 {
			if r.IntN(10) == 0 {
				width, height := 2+r.IntN(20), 1+r.IntN(8)
				s.Resize(width, height)
				output += fmt.Sprintf("<%dx%d>", width, height)
			} else {
				op := ops[r.IntN(len(ops))]
				output += op
				s.Write([]byte(op))
			}
			for y, bound := range s.LineBounds() {
				for x := bound.End; x < s.Columns(); x++ {
					cell := s.Cell(x, y)
					require.Truef(t, cell.Rune == ' ' || cell.Continuation && x == bound.End,
						"seed %d: %q at (%d,%d) past extent %d after %q", seed, cell.Rune, x, y, bound.End, output)
				}
			}
		}
	}
}
