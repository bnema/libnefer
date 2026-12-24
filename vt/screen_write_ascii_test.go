package vt

import (
	"fmt"
	"math/rand"
	"strings"
	"testing"

	renderer "bnema.dev/libnefer/vt/core"
	"github.com/stretchr/testify/require"
)

// randomOutput returns a piece of terminal output. text pieces hold no escape
// sequence.
func randomOutput(r *rand.Rand, width, height int) (piece string, text bool) {
	ascii := func(n int) string {
		b := make([]byte, n)
		for i := range b {
			b[i] = byte(0x20 + r.Intn(0x5f))
		}
		return string(b)
	}
	switch r.Intn(24) {
	default:
		return ascii(1 + r.Intn(2*width)), true
	case 8:
		return ascii(1 + r.Intn(3)), true
	case 9:
		return strings.Repeat("界", 1+r.Intn(width)), true
	case 10:
		return "a\u0301é" + ascii(2) + "\U0001f600x\u0085\x7fy", true
	case 11, 12:
		return "\r\n", true
	case 13:
		return []string{"\t", "\b", "\r", "\a", "\x00", "\x0e", "\x0f", "\x0f"}[r.Intn(8)], true
	case 14, 15:
		return []string{
			"\x1b[m", "\x1b[1;31m", "\x1b[7m", fmt.Sprintf("\x1b[38;5;%dm", r.Intn(256)),
			fmt.Sprintf("\x1b[48;2;%d;2;3m", r.Intn(256)), "\x1b[4:3;58;5;9m",
		}[r.Intn(6)], false
	case 16, 17, 18:
		return fmt.Sprintf("\x1b[%d;%dH", 1+r.Intn(height), 1+r.Intn(width)), false
	case 19:
		return []string{"\x1b[?7l", "\x1b[?7h", "\x1b[?7h", "\x1b[4h", "\x1b[4l", "\x1b[4l"}[r.Intn(6)], false
	case 20:
		return []string{"\x1b(0", "\x1b(B", "\x1b(B", "\x1b)0", "\x1b)B"}[r.Intn(5)], false
	case 21:
		return fmt.Sprintf("\x1b[%db", 1+r.Intn(5)), false
	case 22:
		top := 1 + r.Intn(height)
		return []string{fmt.Sprintf("\x1b[%d;%dr", top, top+r.Intn(height)), "\x1b[r"}[r.Intn(2)], false
	case 23:
		return []string{
			"\x1b[K", "\x1b[2J", "\x1b[3P", "\x1b[2@", "\x1b[L", "\x1b[M", "\x1b7", "\x1b8", "\x1bM",
			"\x1b[?1049h", "\x1b[?1049l", "\x1b_Ga=T,f=32,s=1,v=1;AQIDBA==\x1b\\",
		}[r.Intn(12)], false
	}
}

func requireSameScreen(t *testing.T, want, got *Screen, msg string) {
	t.Helper()
	require.Equal(t, [2]int{want.Row, want.Col}, [2]int{got.Row, got.Col}, "cursor: %s", msg)
	require.Equal(t, want.lastPrinted, got.lastPrinted, "last printed character: %s", msg)
	require.Equal(t, want.Style, got.Style, msg)
	require.Equal(t, want.buffer.boundaries, got.buffer.boundaries, "bounds: %s", msg)
	require.Equal(t, want.buffer.rowIDs, got.buffer.rowIDs, "row IDs: %s", msg)
	require.Equal(t, want.damage, got.damage, "damage: %s", msg)
	require.Equal(t, want.damageGeneration, got.damageGeneration, "damage generation: %s", msg)
	require.Equal(t, want.damageSaturated, got.damageSaturated, msg)
	for y := range want.Rows() {
		require.Equal(t, want.RowCells(y), got.RowCells(y), "row %d: %s", y, msg)
	}
	require.NoError(t, got.frame.CheckInvariants(), msg)
	require.Equal(t, want.frame.StyleCount(), got.frame.StyleCount(), msg)
	wantHistory, gotHistory := want.History().View(), got.History().View()
	require.Equal(t, wantHistory.LogicalBytes(), gotHistory.LogicalBytes(), msg)
	require.Equal(t, wantHistory.Len(), gotHistory.Len(), msg)
	for y := range wantHistory.Len() {
		require.Equal(t, wantHistory.Row(y), gotHistory.Row(y), "history row %d: %s", y, msg)
		require.Equal(t, wantHistory.Bound(y), gotHistory.Bound(y), "history row %d: %s", y, msg)
		require.Equal(t, wantHistory.RowID(y), gotHistory.RowID(y), "history row %d: %s", y, msg)
	}
}

// Runs of ASCII leave the same screen, history and damage as their characters
// printed one by one. The reference screen gets its text through putRune, which
// has no path for runs.
func TestWriteMatchesCharactersPrintedOneByOne(t *testing.T) {
	link, err := renderer.NewCellPayload("e\u0301", "https://example.test")
	require.NoError(t, err)
	for seed := range int64(24) {
		r := rand.New(rand.NewSource(seed))
		width, height := 1+r.Intn(24), 1+r.Intn(6)
		config := HistoryConfig{MaxRows: 24, ChunkRows: 5}
		want, got := NewScreenWithHistory(width, height, config), NewScreenWithHistory(width, height, config)
		screens := []*Screen{want, got}
		// Some runs never clear their damage, which then saturates.
		clears := seed%3 != 0
		var log strings.Builder
		for step := range 150 {
			var out []byte
			for range 1 + r.Intn(6) {
				piece, text := randomOutput(r, width, height)
				out = append(out, piece...)
				if text {
					for _, c := range piece {
						want.putRune(c)
					}
				} else {
					want.Write([]byte(piece))
				}
			}
			fmt.Fprintf(&log, "%q\n", out)
			// Cut the output anywhere, also inside a character.
			for len(out) > 0 {
				n := 1 + r.Intn(len(out))
				got.Write(out[:n])
				out = out[n:]
			}
			if t.Failed() || step%4 == 0 {
				requireSameScreen(t, want, got, fmt.Sprintf("seed %d step %d size %dx%d", seed, step, width, height))
			}
			switch r.Intn(12) {
			case 0:
				width, height = 1+r.Intn(24), 1+r.Intn(6)
				for _, s := range screens {
					s.Resize(width, height)
				}
			case 1, 2:
				x, y := r.Intn(width), r.Intn(height)
				for _, s := range screens {
					if !s.frame.At(x, y).Continuation && (x+1 == width || !s.frame.At(x+1, y).Continuation) {
						s.frame.Set(x, y, renderer.Cell{Rune: 'e', Style: s.Style, Payload: link})
					}
				}
			case 3, 4, 5:
				if clears {
					for _, s := range screens {
						s.ClearDamage()
					}
				}
			}
		}
		requireSameScreen(t, want, got, fmt.Sprintf("seed %d", seed))
		if t.Failed() {
			t.Log(log.String())
		}
	}
}

// A run is the same before the start of a cut character, and after its rest.
func TestRunNextToACutCharacter(t *testing.T) {
	for _, before := range []string{"", "\x1b[4h", "\x1b(0", "\x1b[?7l", "界界界界\r", "\x1b[1;7H", "\x1b[3;8H"} {
		for _, char := range []string{"é", "日", "🙂", "\u0301"} {
			for cut := 1; cut < len(char); cut++ {
				for _, rest := range []string{char[cut:], ""} { // finished or not
					for n := range 10 {
						first, last := "abcdefghi"[:n]+char[:cut], rest+"rstuvwxyz"[:9-n]
						open := func() *Screen {
							s := NewScreenWithHistory(8, 3, HistoryConfig{MaxRows: 8, ChunkRows: 2})
							s.Write([]byte("\x1b[31m" + before))
							s.ClearDamage()
							return s
						}
						want, got := open(), open()
						for _, r := range "abcdefghi"[:n] {
							want.putRune(r)
						}
						msg := fmt.Sprintf("%q, %q | %q", before, first, last)
						got.Write([]byte(first))
						requireSameScreen(t, want, got, "start of "+msg)
						if rest != "" {
							want.putRune([]rune(char)[0])
						}
						for _, r := range "rstuvwxyz"[:9-n] {
							want.putRune(r)
						}
						got.Write([]byte(last))
						if rest == "" && n == 9 {
							got.Write([]byte("z")) // nothing came after the cut character
							want.putRune('z')
						}
						requireSameScreen(t, want, got, msg)
					}
				}
			}
		}
	}
}

// The damage list fills up inside a run, at each of its cells.
func TestRunSaturatesDamageLikeItsCells(t *testing.T) {
	for pending := maxPendingDamage - 4; pending <= maxPendingDamage; pending++ {
		for n := 1; n <= 4; n++ {
			t.Run(fmt.Sprintf("%d pending, run of %d", pending, n), func(t *testing.T) {
				want, got := NewScreen(8, 2), NewScreen(8, 2)
				for _, s := range []*Screen{want, got} {
					for i := range pending {
						s.record(renderer.Damage{Kind: renderer.DamageText, Y: i % 2, Width: 8, Height: 1, Count: 1})
					}
				}
				for i := range n {
					want.record(renderer.Damage{Kind: renderer.DamageText, X: 1 + i, Y: 1, Width: 1, Height: 1, Count: 1})
				}
				got.recordCells(1, 1, n)
				require.Equal(t, want.damage, got.damage)
				require.Equal(t, want.damageGeneration, got.damageGeneration)
				require.Equal(t, want.damageSaturated, got.damageSaturated)
			})
		}
	}
}

func TestPutASCIITakesOnlyPlainRuns(t *testing.T) {
	for _, tt := range []struct {
		name, before, text string
		want               int
	}{
		{"whole run", "", "abcd", 4},
		{"end of the row", "", "abcdefghijkl", 8},
		{"control character", "", "ab\tcd", 2},
		{"DEL", "", "ab\x7f", 2},
		{"multi-byte character", "", "abé", 2},
		{"starts with an escape", "", "\x1b[m", 0},
		{"pending wrap", "abcdefgh", "ab", 0},
		{"insert mode", "\x1b[4h", "ab", 0},
		{"line drawing in G0", "\x1b(0", "ab", 0},
		{"line drawing in G1", "\x1b)0\x0e", "ab", 0},
		{"before a wide character", "abc界\r", "abcdefgh", 3},
		{"ends before a wide character", "ab界\r", "ab", 2},
		{"ends on a wide character", "ab界\r", "abc", 2},
		{"on a wide character", "界\r", "ab", 0},
		{"inside a wide character", "界\r\x1b[C", "ab", 0},
	} {
		t.Run(tt.name, func(t *testing.T) {
			s := NewScreen(8, 2)
			s.Write([]byte(tt.before))
			require.Equal(t, tt.want, s.putASCII([]byte(tt.text)))
		})
	}
}

func TestWriteASCIIToAScreenWithoutCells(t *testing.T) {
	for _, size := range [][2]int{{0, 0}, {8, 0}, {0, 3}} {
		s := NewScreen(size[0], size[1])
		require.NotPanics(t, func() { s.Write([]byte("ab")) }, "%v", size)
		require.Zero(t, s.Col, "%v", size)
	}
}
