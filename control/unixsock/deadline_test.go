package unixsock

import (
	"context"
	"testing"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"bnema.dev/libnefer/control"
)

// socketFirst has a deadline that its context has not reported yet, as when
// the socket deadline set from it fires before the context's own timer.
type socketFirst struct{ context.Context }

func (socketFirst) Deadline() (time.Time, bool) { return time.Now().Add(time.Second), true }

func TestSocketDeadlineFiringFirstIsDeadlineExceeded(t *testing.T) {
	t.Run("round trip", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			tr, _ := newPipePeer(t)
			_, err := tr.RoundTrip(socketFirst{context.Background()}, control.Request{Op: "hello"})
			assert.ErrorIs(t, err, context.DeadlineExceeded)
		})
	})
	t.Run("handshake", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			c, _ := newStreamPeer(t, "")
			_, err := handshake(socketFirst{context.Background()}, c)
			assert.ErrorIs(t, err, context.DeadlineExceeded)
		})
	})
}

func TestHandshakeCancelled(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c, p := newStreamPeer(t, "")
		ctx, cancel := context.WithCancel(context.Background())
		errc := make(chan error, 1)
		go func() {
			_, err := handshake(ctx, c)
			errc <- err
		}()
		<-p.req
		synctest.Wait() // waiting for the ack
		cancel()
		assert.ErrorIs(t, <-errc, context.Canceled)
	})
}

func TestRoundTripOnBrokenConnection(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		tr, _ := newPipePeer(t)
		require.NoError(t, tr.conn.Close()) // behind the transport's back
		_, err := tr.RoundTrip(context.Background(), control.Request{Op: "hello"})
		assert.ErrorContains(t, err, "set deadline")
	})
}

// TestQueuedCallTakingItsTurnAfterClose frees the turn and closes at once, so
// the waiter finds the transport closed after getting it. The waiter can still
// win that race, hence the repetitions.
func TestQueuedCallTakingItsTurnAfterClose(t *testing.T) {
	refused := 0
	for range 32 {
		synctest.Test(t, func(t *testing.T) {
			tr, _ := newPipePeer(t)
			tr.sem <- struct{}{}
			errc := make(chan error, 1)
			go func() { errc <- tr.acquire(context.Background()) }()
			synctest.Wait()
			<-tr.sem
			require.NoError(t, tr.Close())
			// nil when the waiter ran before Close.
			if err := <-errc; err != nil {
				require.ErrorIs(t, err, control.ErrClosed)
				require.Empty(t, tr.sem, "a refused call gives its turn back")
				refused++
			}
		})
	}
	require.NotZero(t, refused, "Close never came first")
}
