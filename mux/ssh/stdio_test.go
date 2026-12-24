package ssh

import (
	"io"
	"os"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestProcessStdinPumpIsSingleton(t *testing.T) {
	require.Same(t, stdinPumpFor(os.Stdin), stdinPumpFor(os.Stdin))
}

func TestStdioCloseLeavesProcessStdinOpen(t *testing.T) {
	require.NoError(t, Stdio().Close())
	_, err := os.Stdin.Stat()
	require.NoError(t, err)
	_, err = os.Stdout.Stat()
	require.NoError(t, err)
}

// A chunk that arrives while a reader closes stays for the next one, whichever
// side wins the race.
func TestStdinPumpClosedReaderConsumesNothing(t *testing.T) {
	for range 500 {
		pump := &stdinPump{chunks: make(chan readResult, 1)}
		done := make(chan struct{})
		first := make(chan int, 1)
		go func() {
			n, _ := pump.read(done, make([]byte, 8))
			first <- n
		}()
		go close(done)
		pump.chunks <- readResult{data: []byte("input")}
		if <-first != 0 {
			continue // read before the close
		}
		dst := make([]byte, 8)
		n, err := pump.read(make(chan struct{}), dst)
		require.NoError(t, err)
		require.Equal(t, "input", string(dst[:n]))
	}
}

// A chunk holds what was read, not a whole read buffer.
func TestAllocStdinPumpChunks(t *testing.T) {
	r, w := io.Pipe()
	pump := &stdinPump{chunks: make(chan readResult, 1)}
	go pump.run(r)
	go func() {
		for _, text := range []string{"abc", "def"} {
			_, _ = w.Write([]byte(text))
		}
		_ = w.Close()
	}()
	first, second := <-pump.chunks, <-pump.chunks
	require.Equal(t, "abc", string(first.data), "the next read must not overwrite it")
	require.Equal(t, "def", string(second.data))
	require.LessOrEqual(t, cap(first.data), 64)
	require.ErrorIs(t, (<-pump.chunks).err, io.EOF)
}

func TestStdinPumpReadsAcrossChunksAndReportsTheEnd(t *testing.T) {
	r, w := io.Pipe()
	pump := &stdinPump{chunks: make(chan readResult, 1)}
	go pump.run(r)
	go func() {
		_, _ = w.Write([]byte("abc"))
		_ = w.Close()
	}()
	done := make(chan struct{})
	got, err := io.ReadAll(stdinReader{pump: pump, done: done})
	require.NoError(t, err)
	require.Equal(t, "abc", string(got))
	_, err = pump.read(done, make([]byte, 1))
	require.ErrorIs(t, err, io.EOF)
}
