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
)

// unfinished are sequences without their end.
var unfinished = []struct{ name, start, fill string }{
	{"OSC", "\x1b]2;t", "t"},
	{"DCS", "\x1bPq", "d"},
	{"SOS", "\x1bXs", "s"},
	{"PM", "\x1b^p", "p"},
	{"APC", "\x1b_a", "a"},
	{"Kitty", "\x1b_Ga=q,i=1;", "A"},
	{"CSI", "\x1b[3", "0"},
}

func TestUnfinishedSequenceDoesNotHideOutput(t *testing.T) {
	for _, kind := range unfinished {
		for _, size := range []int{0, sequenceLimit + 100} {
			start := kind.start + strings.Repeat(kind.fill, size)
			for _, tt := range []struct{ name, then, want string }{
				{"prompt", "\r\n\x1b[0m\x1b[2J\x1b[Hok", "ok"},
				{"reset", "\x1bcok", "ok"},
				{"CAN", "\x18ok", "xok"},
				{"SUB", "\x1aok", "xok"},
				{"another string", "\x1b]0;new\aok", "xok"},
				{"ST", "\x1b\\ok", "xok"},
				{"two ESC", "\x1b\x1b[1mok", "xok"},
				{"ESC then CAN", "\x1b\x18ok", "xok"},
			} {
				t.Run(fmt.Sprintf("%s, %d bytes more, %s", kind.name, size, tt.name), func(t *testing.T) {
					output := []byte("x" + start + tt.then)
					s := writeAll(smallScreen(), output)
					require.Equal(t, tt.want, strings.TrimRight(rowText(s.RowCells(0)), " "))
					cuts := everyPlace(output)
					if size > 0 {
						cuts = []int{1, 2, 3, sequenceLimit, sequenceLimit + 1, sequenceLimit + 2}
						for i := 1 + len(start) - 1; i < len(output); i++ {
							cuts = append(cuts, i)
						}
					}
					requireCommandCuts(t, output, cuts)
				})
			}
		}
	}
}

// An ESC that starts another sequence ends a string as ST does. CAN and SUB
// cancel it.
func TestHowAStringEnds(t *testing.T) {
	const image = "a=T,f=32,s=1,v=1,i=1,q=2;AAAAAA=="
	for _, tt := range []struct {
		end     string
		applied bool
	}{
		{"\x1b\\", true},
		{"\x1b[m", true},
		{"\x1b\x1b\\", true},
		{"\x18", false},
		{"\x1a", false},
		{"\x18\x1b\\", false},
	} {
		t.Run(fmt.Sprintf("%q", tt.end), func(t *testing.T) {
			s := smallScreen()
			var clipboard, replies []string
			s.OnClipboard = func(b64 string) { clipboard = append(clipboard, b64) }
			s.OnResponse = func(b []byte) { replies = append(replies, string(b)) }
			s.OnNotify = func(_, body string) { replies = append(replies, body) }
			s.SetDefaultColors(vt.RGB{}, vt.RGB{}, true)
			s.Write([]byte("\x1b]2;old\a"))
			for _, start := range []string{"\x1b]2;new", "\x1b]52;c;aGk=", "\x1b]9;note", "\x1b]11;?", "\x1b_G" + image} {
				s.Write([]byte(start + tt.end))
			}
			if !tt.applied {
				require.Equal(t, "old", s.TerminalTitle())
				require.Empty(t, clipboard)
				require.Empty(t, replies)
				require.Nil(t, s.GraphicsSnapshot())
				return
			}
			require.Equal(t, "new", s.TerminalTitle())
			require.Equal(t, []string{"aGk="}, clipboard)
			require.Equal(t, []string{"note", "\x1b]11;rgb:0000/0000/0000\x1b\\"}, replies)
			require.Len(t, s.GraphicsSnapshot().Placements(), 1)
		})
	}
}

func TestCanceledKittyCommandDropsItsChunks(t *testing.T) {
	const first, last = "\x1b_Ga=T,f=32,s=1,v=1,i=1,q=2,m=1;AAAA\x1b\\", "\x1b_Gm=0,q=2;AA==\x1b\\"
	placements := func(output string) int {
		s := writeAll(smallScreen(), []byte(output))
		if g := s.GraphicsSnapshot(); g != nil {
			return len(g.Placements())
		}
		return 0
	}
	require.Equal(t, 1, placements(first+last))
	require.Zero(t, placements(first+"\x1b_Gm=1;AA\x18"+last))
	require.Zero(t, placements(first+"\x1b_Gm=1;!!\x1b\\"+last), "as an invalid one")
}

// tmux passthrough doubles each ESC. Outside tmux the first one ends the DCS,
// and what it carries is read.
func TestTmuxPassthroughOutsideTmux(t *testing.T) {
	output := []byte("a\x1bPtmux;\x1b\x1b]2;title\a\x1b\\b")
	s := writeAll(smallScreen(), output)
	require.Equal(t, "title", s.TerminalTitle())
	require.Equal(t, "ab       ", rowText(s.RowCells(0)))
	requireCommandCuts(t, output, everyPlace(output))
}

func TestEndInsideShortSequences(t *testing.T) {
	for _, tt := range []struct{ output, want string }{
		{"a\x1b[3\x1b[1mb", "ab"},
		{"a\x1b[3\x18mb", "amb"},
		{"a\x1b[3\x1amb", "amb"},
		{"a\x1b[3\x1bcb", "b"},
		{"a\x1b(\x1bcb", "b"},
		{"a\x1b(\x18qb", "aqb"},
		{"a\x1b(0\x1b(\x1b[mq", "a─"},
		{"a\x18b\x1ac", "abc"},
	} {
		s := writeAll(smallScreen(), []byte(tt.output))
		require.Equal(t, tt.want, strings.TrimRight(rowText(s.RowCells(0)), " "), "%q", tt.output)
		requireCommandCuts(t, []byte(tt.output), everyPlace([]byte(tt.output)))
	}
}

func TestResetAfterRandomBytes(t *testing.T) {
	for _, size := range []int{16 << 10, 256 << 10, 1 << 20} {
		runs := 100
		if size == 1<<20 || testing.Short() || raceEnabled {
			runs = 15
		}
		for seed := range runs {
			r := rand.New(rand.NewPCG(uint64(seed), uint64(size)))
			output := make([]byte, size)
			for i := range output {
				output[i] = byte(r.Uint32())
			}
			s := vt.NewScreenWithHistory(80, 24, vt.HistoryConfig{MaxRows: 100})
			for part := range slices.Chunk(output, 4<<10) {
				s.Write(part)
			}
			s.Write([]byte("\x1bcprompt $"))
			require.Equal(t, "prompt $", string(bytes.TrimRight([]byte(rowText(s.RowCells(0))), " ")), "%d bytes, seed %d", size, seed)
		}
	}
}
