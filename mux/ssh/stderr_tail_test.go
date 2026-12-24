package ssh

import (
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/stretchr/testify/require"
)

const denied = "user@host: Permission denied (publickey)."

// ssh writes the cause last, after whatever banner the server sends.
func TestStderrKeepsTheCauseAfterALongBanner(t *testing.T) {
	sink := NewStderr(0)
	for range 200 {
		_, _ = sink.Write([]byte("*** Authorized use only. All activity is logged. ***\r\n"))
	}
	_, _ = sink.Write([]byte(denied + "\r\n"))

	text := sink.String()
	require.LessOrEqual(t, len(text), 512)
	require.True(t, strings.HasSuffix(text, "\n"+denied), "%q", text)
	require.True(t, strings.HasPrefix(text, "*** Authorized"), "cut on a line start: %q", text)
	require.Equal(t, FailureAuthentication, Classify(text))
}

func TestStderrZeroValue(t *testing.T) {
	var sink Stderr
	n, err := sink.Write([]byte(strings.Repeat("a", 10000) + "end"))
	require.NoError(t, err)
	require.Equal(t, 10003, n)
	require.Equal(t, strings.Repeat("a", 509)+"end", sink.String())
}

// An escape sequence or a rune cut between two writes, or by the limit, leaves
// nothing behind.
func TestStderrNeverShowsTheRestOfAnEscape(t *testing.T) {
	const input = "a\x1b[38;5;196mé\x1b]0;title\x07b\x1b]8;;url\x1b\\c\x1b=d\x00\xff\xc3é"
	for split := range len(input) + 1 {
		sink := NewStderr(0)
		_, _ = sink.Write([]byte(input[:split]))
		_, _ = sink.Write([]byte(input[split:]))
		require.Equal(t, "aébcdé", sink.String(), "split at %d", split)
	}
	for limit := 1; limit <= len("aébcdé"); limit++ {
		sink := NewStderr(limit)
		_, _ = sink.Write([]byte(input))
		require.True(t, strings.HasSuffix("aébcdé", sink.String()), "limit %d: %q", limit, sink.String())
		require.True(t, utf8.ValidString(sink.String()), "limit %d", limit)
	}
}

// Sequences with intermediate bytes, strings and interrupted sequences go away
// whole.
func TestStderrDropsWholeSequences(t *testing.T) {
	for _, sequence := range []string{
		"\x1b(B", "\x1b#8", "\x1bPq#0;1\x1b\\", "\x1b_app\x1b\\", "\x1b^pm\x1b\\", "\x1bXsos\x1b\\",
		"\x1b\x1b[31m", "\x1b[3\x1b[0m",
	} {
		sink := NewStderr(0)
		_, _ = sink.Write([]byte("a" + sequence + "b"))
		require.Equal(t, "ab", sink.String(), "%q", sequence)
	}
}

// A sequence that never ends hides at most the rest of its line.
func TestStderrNewlineEndsASequence(t *testing.T) {
	for _, sequence := range []string{"\x1b", "\x1b(", "\x1b[", "\x1b[31", "\x1b]0;title", "\x1bPq", "\x1b_app\x1b"} {
		var sink Stderr
		_, _ = sink.Write([]byte("a" + sequence + "\n" + denied))
		require.Equal(t, "a\n"+denied, sink.String(), "%q", sequence)
		require.Equal(t, FailureAuthentication, sink.Failure(), "%q", sequence)
	}
}

// Failure reads all that is kept, not only what String shows.
func TestStderrFailureReadsAllKeptText(t *testing.T) {
	sink := NewStderr(0)
	_, _ = sink.Write([]byte(denied + "\n" + strings.Repeat("debug1: closing\n", 100)))
	require.Equal(t, FailureNone, Classify(sink.String()))
	require.Equal(t, FailureAuthentication, sink.Failure())
	require.Equal(t, FailureNone, new(Stderr).Failure())
}

func TestAllocStderrWrite(t *testing.T) {
	sink := NewStderr(64)
	line := []byte("\x1b[31mline é\x1b[0m\n")
	_, _ = sink.Write(line)
	require.Zero(t, testing.AllocsPerRun(100, func() { _, _ = sink.Write(line) }))
}
