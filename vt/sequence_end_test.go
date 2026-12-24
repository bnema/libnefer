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

// An ESC that starts another sequence ends a string. The string is applied, but
// for the clipboard and Kitty commands, which may have been cut: they need ST, or
// the doubled ESC of tmux passthrough. CAN and SUB cancel all of them.
func TestHowAStringEnds(t *testing.T) {
	const image = "a=T,f=32,s=1,v=1,i=1,q=2;AAAAAA=="
	for _, tt := range []struct {
		end               string
		applied, commands bool
	}{
		{"\x1b\\", true, true},
		{"\x1b\x1b\\", true, true},
		{"\x1b\x1b[m", true, true},
		{"\x1b[m", true, false},
		{"\x1b7", true, false},
		{"\x18", false, false},
		{"\x1a", false, false},
		{"\x18\x1b\\", false, false},
	} {
		t.Run(fmt.Sprintf("%q", tt.end), func(t *testing.T) {
			s := smallScreen()
			var clipboard, replies []string
			s.OnClipboard = func(b64 string) { clipboard = append(clipboard, b64) }
			s.OnResponse = func(b []byte) { replies = append(replies, string(b)) }
			s.OnNotify = func(_, body string) { replies = append(replies, body) }
			s.OnProgress = func(errored bool) { replies = append(replies, fmt.Sprintf("progress %t", errored)) }
			s.SetDefaultColors(vt.RGB{}, vt.RGB{}, true)
			s.Write([]byte("\x1b]2;old\a"))
			for _, start := range []string{"\x1b]2;new", "\x1b]52;c;aGk=", "\x1b]9;note", "\x1b]9;4;2", "\x1b]11;?", "\x1b_G" + image} {
				s.Write([]byte(start + tt.end))
			}
			if tt.applied {
				require.Equal(t, "new", s.TerminalTitle())
				require.Equal(t, []string{"note", "progress true", "\x1b]11;rgb:0000/0000/0000\x1b\\"}, replies)
			} else {
				require.Equal(t, "old", s.TerminalTitle())
				require.Empty(t, replies)
			}
			if tt.commands {
				require.Equal(t, []string{"aGk="}, clipboard)
				require.Len(t, s.GraphicsSnapshot().Placements(), 1)
			} else {
				require.Empty(t, clipboard)
				require.Nil(t, s.GraphicsSnapshot())
			}
		})
	}
}

// Whatever follows them, but ST and a doubled ESC.
var afterCut = []string{"\x1b[m", "\x1bc", "\x1b]0;x\a"}

func TestCutClipboardIsNotSet(t *testing.T) {
	const whole = "\x1b]52;c;aGVsbG8gd29ybGQ="
	for i := 1; i <= len(whole); i++ {
		for _, after := range afterCut {
			output := []byte(whole[:i] + after)
			s := smallScreen()
			s.OnClipboard = func(b64 string) { t.Fatalf("%q sets the clipboard to %q", output, b64) }
			s.Write(output)
			requireCommandCuts(t, output, everyPlace(output))
		}
	}
}

func TestCutKittyCommandIsNotRun(t *testing.T) {
	const image = "\x1b_Ga=T,f=32,s=1,v=1,i=1,q=2;AAAAAA==\x1b\\"
	const first, last = "\x1b_Ga=T,f=32,s=1,v=1,i=2,q=2,m=1;AAAA\x1b\\", "\x1b_Gm=0,q=2;AA==\x1b\\"
	placements := func(output string) int {
		requireCommandCuts(t, []byte(output), everyPlace([]byte(output)))
		return len(writeAll(smallScreen(), []byte(output)).GraphicsSnapshot().Placements())
	}
	for _, after := range []string{"\x1b[m", "\x1b]0;x\a"} { // a reset removes the image
		require.Equal(t, 1, placements(image+"\x1b_Ga=d"+after), "%q", after)
		require.Equal(t, 1, placements(image+first+"\x1b_Gm=0,q=2;AA=="+after), "last chunk, %q", after)
		require.Equal(t, 1, placements(image+first+"\x1b_Gm=1,q=2;"+after+last), "its chunks are dropped, %q", after)
	}
	require.Equal(t, 2, placements(image+first+last))
	for _, end := range []string{"\x1b\\", "\x9c", "\x1b\x1b\\"} {
		require.Zero(t, placements(image+"\x1b_Ga=d"+end), "%q", end)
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
	const image = "\x1b_Ga=T,f=32,s=1,v=1,i=1,q=2,C=1;AAAAAA=="
	for _, tt := range []struct {
		carried, title string
		clipboard      []string
		images         int
	}{
		{"\x1b]2;title\a", "title", nil, 0},
		{"\x1b]2;title\x1b\\", "title", nil, 0},
		{"\x1b]52;c;aGk=\a", "", []string{"aGk="}, 0},
		{"\x1b]52;c;aGk=\x1b\\", "", []string{"aGk="}, 0},
		{image + "\x1b\\", "", nil, 1},
	} {
		output := []byte("a\x1bPtmux;" + strings.ReplaceAll(tt.carried, "\x1b", "\x1b\x1b") + "\x1b\\b")
		s := smallScreen()
		var clipboard []string
		s.OnClipboard = func(b64 string) { clipboard = append(clipboard, b64) }
		s.Write(output)
		require.Equal(t, tt.title, s.TerminalTitle(), "%q", output)
		require.Equal(t, tt.clipboard, clipboard, "%q", output)
		if tt.images > 0 {
			require.Len(t, s.GraphicsSnapshot().Placements(), tt.images, "%q", output)
		}
		require.Equal(t, "ab       ", rowText(s.RowCells(0)), "%q", output)
		requireCommandCuts(t, output, everyPlace(output))
	}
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
		switch {
		case raceEnabled && size > 16<<10:
			continue
		case size == 1<<20 || testing.Short() || raceEnabled:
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
