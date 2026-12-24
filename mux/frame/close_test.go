package frame

import (
	"io"
	"testing"
	"testing/synctest"

	"github.com/stretchr/testify/require"
)

// TestFramerCloseDuringSend closes while the writer is blocked: the sender
// leaves at once, and the write that Close breaks is remembered as ErrClosed.
func TestFramerCloseDuringSend(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		pr, pw := io.Pipe()
		sent := make(chan error, 1)
		framer := NewFramer(pr, pw, func() error {
			synctest.Wait() // the sender saw the close while the write still blocks
			return pr.Close()
		})
		go func() { sent <- framer.Send([]byte("blocked")) }()
		synctest.Wait()
		require.NoError(t, framer.Close())
		require.ErrorIs(t, <-sent, ErrClosed)
		require.ErrorIs(t, framer.writeErr, ErrClosed)
	})
}

// TestFramerCloseDuringBodyRead: a frame cut off by Close reads as io.EOF.
func TestFramerCloseDuringBodyRead(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		pr, pw := io.Pipe()
		framer := NewFramer(pr, io.Discard, pw.Close)
		received := make(chan error, 1)
		go func() {
			_, err := framer.Recv()
			received <- err
		}()
		_, err := pw.Write([]byte{0, 0, 0, 2, 'x'}) // half a body
		require.NoError(t, err)
		synctest.Wait()
		require.NoError(t, framer.Close())
		require.ErrorIs(t, <-received, io.EOF)
	})
}

// TestFramerCloseDrainsAfterWriteError closes with a frame still queued. The
// writer takes it either from the queue or while draining, chosen at random, so
// repeat until both have surely happened.
func TestFramerCloseDrainsAfterWriteError(t *testing.T) {
	for range 64 {
		synctest.Test(t, func(t *testing.T) {
			pr, pw := io.Pipe()
			framer := NewFramer(pr, pw, pr.Close)
			require.NoError(t, framer.SendAsync([]byte("blocked")))
			synctest.Wait()
			require.NoError(t, framer.SendAsync([]byte("queued")))
			require.NoError(t, framer.Close())
			require.ErrorIs(t, framer.writeErr, ErrClosed)
		})
	}
}
