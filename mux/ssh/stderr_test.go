package ssh

import (
	"strings"
	"sync"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestStderrBoundsAndSanitizes(t *testing.T) {
	sink := NewStderr(16)
	input := []byte("\x1b[31mok\x1b[0m\x00" + strings.Repeat("z", 100))
	written, err := sink.Write(input)
	require.NoError(t, err)
	require.Equal(t, len(input), written)
	require.Len(t, sink.ring, 16)
	require.Equal(t, strings.Repeat("z", 16), sink.String())
	require.NotContains(t, sink.String(), "\x1b")
	require.NotContains(t, sink.String(), "\x00")
	require.LessOrEqual(t, len(sink.String()), diagnosticLimit)

	written, err = sink.Write([]byte("more"))
	require.NoError(t, err)
	require.Equal(t, 4, written)
	require.Equal(t, strings.Repeat("z", 12)+"more", sink.String())
}

func TestStderrDefaultLimits(t *testing.T) {
	sink := NewStderr(0)
	_, err := sink.Write([]byte(strings.Repeat("A", 20000)))
	require.NoError(t, err)
	require.Len(t, sink.ring, defaultStderrLimit)
	require.Equal(t, strings.Repeat("A", diagnosticLimit), sink.String())
}

func TestStderrConcurrentWriteAndString(t *testing.T) {
	sink := NewStderr(0)
	var wg sync.WaitGroup
	for range 4 {
		wg.Go(func() {
			for range 200 {
				_, _ = sink.Write([]byte("\x1b[31mx\x1b[0m"))
			}
		})
		wg.Go(func() {
			for range 200 {
				_ = sink.String()
			}
		})
	}
	wg.Wait()
	require.NotContains(t, sink.String(), "\x1b")
}
