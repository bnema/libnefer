package vt

import (
	"fmt"
	"math/rand/v2"
	"strings"
	"testing"

	renderer "bnema.dev/libnefer/vt/core"
	"github.com/stretchr/testify/require"
)

// logicalLines joins history and the visible grid into the lines the child
// printed: a soft row continues into the next one.
func logicalLines(t *testing.T, s *Screen) []string {
	t.Helper()
	var lines []string
	var line strings.Builder
	add := func(row []renderer.Cell, bound LineBound) {
		if bound.Soft {
			row = row[:bound.End]
		}
		for _, cell := range row {
			if !cell.Continuation {
				line.WriteRune(cell.Rune)
			}
		}
		if !bound.Soft {
			lines = append(lines, strings.TrimRight(line.String(), " "))
			line.Reset()
		}
	}
	view := s.History().View()
	for i := range view.Len() {
		add(view.Row(i), view.Bound(i))
	}
	bounds := s.LineBounds()
	for y := range s.Rows() {
		add(s.RowCells(y), bounds[y])
	}
	if line.Len() > 0 {
		lines = append(lines, strings.TrimRight(line.String(), " "))
	}
	for len(lines) > 0 && lines[len(lines)-1] == "" {
		lines = lines[:len(lines)-1]
	}
	return lines
}

// checkResizeKeepsText turns ops into sequential output (words, wide
// characters, styles, erased line ends, newlines) interleaved with resizes, and
// requires history plus screen to hold exactly the printed lines.
func checkResizeKeepsText(t *testing.T, ops []byte) {
	t.Helper()
	words := []string{"a", "word", "0123456789", "界", "漢字かな", "x界y", "long-" + strings.Repeat("=", 37)}
	styles := []string{"\x1b[m", "\x1b[41m", "\x1b[7m", "\x1b[4m", "\x1b[48;2;1;2;3m"}
	s := NewScreenWithHistory(20, 5, HistoryConfig{MaxRows: 1 << 20, MaxBytes: 1 << 30})
	var want []string
	var line strings.Builder
	var trace strings.Builder
	write := func(text string) {
		trace.WriteString(text)
		s.Write([]byte(text))
	}
	endLine := func() {
		want = append(want, strings.TrimRight(line.String(), " "))
		line.Reset()
		write("\r\n")
	}
	for i := 0; i+1 < len(ops); i += 2 {
		op, arg := int(ops[i]%10), int(ops[i+1])
		switch op {
		case 0, 1, 2:
			word := words[arg%len(words)]
			line.WriteString(word)
			write(word)
		case 3:
			spaces := strings.Repeat(" ", 1+arg%12)
			line.WriteString(spaces)
			write(spaces)
		case 4:
			write(styles[arg%len(styles)])
		case 5:
			endLine()
		case 6:
			// The space absorbs an erase at a pending wrap.
			write(" \x1b[K\x1b[m")
			endLine()
		default:
			width, height := 2+arg%48, 1+(arg/48+int(ops[i]/10))%10
			s.Resize(width, height)
			fmt.Fprintf(&trace, "<%dx%d>", width, height)
			assertNoOrphanWideCells(t, s)
			got := logicalLines(t, s)
			expected := append(append([]string(nil), want...), strings.TrimRight(line.String(), " "))
			for len(expected) > 0 && expected[len(expected)-1] == "" {
				expected = expected[:len(expected)-1]
			}
			require.Equal(t, expected, got, "after resize to %dx%d, output %q", width, height, trace.String())
		}
	}
}

func TestResizeNeverLosesText(t *testing.T) {
	for seed := range uint64(400) {
		r := rand.New(rand.NewPCG(seed, 0x7e512e))
		ops := make([]byte, 2+2*r.IntN(120))
		for i := range ops {
			ops[i] = byte(r.IntN(256))
		}
		checkResizeKeepsText(t, ops)
		if t.Failed() {
			t.Fatalf("seed %d", seed)
		}
	}
}

func FuzzResizeNeverLosesText(f *testing.F) {
	f.Add([]byte{0, 6, 5, 0, 7, 3, 7, 46})
	f.Add([]byte{0, 4, 3, 2, 4, 1, 0, 6, 8, 2, 0, 3, 9, 200})
	f.Fuzz(func(t *testing.T, ops []byte) {
		if len(ops) > 400 {
			t.Skip("long inputs add no new states")
		}
		checkResizeKeepsText(t, ops)
	})
}
