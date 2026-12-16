package control_test

import (
	"context"
	"io"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"

	"bnema.dev/libnefer/control"
	"bnema.dev/libnefer/control/controltest"
	controlmocks "bnema.dev/libnefer/internal/mocks/control"
)

func backoff(attempts int) control.Option {
	return control.WithBackoff(100*time.Millisecond, 400*time.Millisecond, attempts)
}

// next calls Next and fails the test on an error.
func next(t *testing.T, s *control.Subscription) control.Event {
	t.Helper()
	ev, err := s.Next(context.Background())
	require.NoError(t, err)
	return ev
}

func TestSubscribeReconnect(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		d := scripted(t, "reconnect.jsonl")
		s := subscribe(t, d, backoff(3))

		assert.Equal(t, control.EventReset, next(t, s).Kind)
		assert.EqualValues(t, 4, next(t, s).Rev)

		t0 := time.Now()
		ev := next(t, s)
		assert.Equal(t, control.EventDisconnected, ev.Kind)
		assert.ErrorIs(t, ev.Err, io.EOF)

		ev = next(t, s)
		assert.Equal(t, control.EventReset, ev.Kind)
		assert.EqualValues(t, 4, ev.Rev)
		assert.False(t, ev.Restarted)
		assert.Equal(t, 300*time.Millisecond, time.Since(t0))

		ev = next(t, s)
		assert.Equal(t, control.EventState, ev.Kind)
		assert.EqualValues(t, 6, ev.Rev)
		assert.EqualValues(t, 4, ev.Prev)

		t1 := time.Now()
		assert.Equal(t, control.EventDisconnected, next(t, s).Kind)
		ev = next(t, s)
		assert.Equal(t, control.EventReset, ev.Kind)
		assert.EqualValues(t, 2, ev.Rev)
		assert.True(t, ev.Restarted)
		// The budget was cleared by connection 3: first wait is 100ms again.
		assert.Equal(t, 100*time.Millisecond, time.Since(t1))
		d.AssertNumberOfCalls(t, "DialStream", 4)
	})
}

func TestSubscribeReconnectCancelDuringBackoff(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		d := scripted(t, "reconnect.jsonl")
		s := subscribe(t, d, backoff(3))
		for range 3 { // reset, state, disconnected
			next(t, s)
		}
		ctx, cancel := context.WithCancel(context.Background())
		timer := time.AfterFunc(50*time.Millisecond, cancel)
		defer timer.Stop()
		_, err := s.Next(ctx)
		assert.Equal(t, context.Canceled, err)
		d.AssertNumberOfCalls(t, "DialStream", 1)

		start := time.Now()
		ev := next(t, s)
		assert.Equal(t, control.EventReset, ev.Kind)
		assert.EqualValues(t, 4, ev.Rev)
		assert.Equal(t, 300*time.Millisecond, time.Since(start))
	})
}

func TestSubscribeProtocolRecovery(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var closes atomic.Int32
		d := scriptedCount(t, "protocol.jsonl", &closes)
		s := subscribe(t, d, control.WithBackoff(100*time.Millisecond, 400*time.Millisecond, 5))

		ev := next(t, s)
		assert.Equal(t, control.EventReset, ev.Kind)
		assert.EqualValues(t, 3, ev.Rev)

		ev = next(t, s) // state rev 3 prev 3
		assert.Equal(t, control.EventDisconnected, ev.Kind)
		assert.ErrorIs(t, ev.Err, control.ErrProtocol)
		assert.EqualValues(t, 1, closes.Load())

		ev = next(t, s) // duplicate reset
		assert.Equal(t, control.EventReset, ev.Kind)
		assert.EqualValues(t, 3, ev.Rev)
		assert.False(t, ev.Restarted)

		ev = next(t, s) // prev 4, last 3
		assert.Equal(t, control.EventDisconnected, ev.Kind)
		assert.ErrorIs(t, ev.Err, control.ErrProtocol)
		assert.EqualValues(t, 2, closes.Load())

		ev = next(t, s) // state before reset
		assert.Equal(t, control.EventDisconnected, ev.Kind)
		assert.ErrorIs(t, ev.Err, control.ErrProtocol)
		assert.EqualValues(t, 3, closes.Load())

		ev = next(t, s)
		assert.Equal(t, control.EventReset, ev.Kind)
		assert.EqualValues(t, 7, ev.Rev)
		ev = next(t, s)
		assert.Equal(t, control.EventState, ev.Kind)
		assert.EqualValues(t, 8, ev.Rev)
		d.AssertNumberOfCalls(t, "DialStream", 4)
	})
}

func TestSubscribeProtocolLoopEndsInReconnectError(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		d := scripted(t, "protocol-loop.jsonl")
		s := subscribe(t, d, backoff(3))
		start := time.Now()

		var resets int
		var err error
		for {
			var ev control.Event
			ev, err = s.Next(context.Background())
			if err != nil {
				break
			}
			switch ev.Kind {
			case control.EventReset:
				resets++
				assert.EqualValues(t, 3, ev.Rev)
			case control.EventDisconnected:
				assert.ErrorIs(t, ev.Err, control.ErrProtocol)
			default:
				t.Fatalf("unexpected %v", ev.Kind)
			}
		}
		assert.ErrorIs(t, err, control.ErrReconnect)
		assert.ErrorIs(t, err, control.ErrProtocol)
		assert.Equal(t, 4, resets)
		assert.Equal(t, 700*time.Millisecond, time.Since(start))
		d.AssertNumberOfCalls(t, "DialStream", 4)

		_, err2 := s.Next(context.Background())
		assert.Equal(t, err, err2)
		d.AssertNumberOfCalls(t, "DialStream", 4)
	})
}

func TestSubscribeReconnectBudget(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		d := scripted(t, "flaky.jsonl")
		s := subscribe(t, d, control.WithBackoff(100*time.Millisecond, 250*time.Millisecond, 3))
		assert.Equal(t, control.EventReset, next(t, s).Kind)
		assert.Equal(t, control.EventDisconnected, next(t, s).Kind)

		start := time.Now()
		_, err := s.Next(context.Background())
		assert.ErrorIs(t, err, control.ErrReconnect)
		assert.ErrorIs(t, err, control.ErrBusy)
		assert.Equal(t, 550*time.Millisecond, time.Since(start))
		d.AssertNumberOfCalls(t, "DialStream", 4)

		_, err2 := s.Next(context.Background())
		assert.Equal(t, err, err2)
		d.AssertNumberOfCalls(t, "DialStream", 4)
	})
}

func TestSubscribeReconnectDisabled(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		d := scripted(t, "flaky.jsonl")
		s := subscribe(t, d, control.WithBackoff(time.Millisecond, time.Millisecond, 0))
		assert.Equal(t, control.EventReset, next(t, s).Kind)
		assert.Equal(t, control.EventDisconnected, next(t, s).Kind)
		_, err := s.Next(context.Background())
		assert.ErrorIs(t, err, control.ErrReconnect)
		d.AssertNumberOfCalls(t, "DialStream", 1)
	})
}

func TestSubscribeReconnectTerminalDialError(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		d := controlmocks.NewMockStreamDialer(t)
		st := scriptedStream(t, controltest.StreamConn{
			Lines: [][]byte{[]byte(`{"event":"state","rev":1,"reset":true,"state":{"output":"H"}}`)},
			End:   controltest.StreamDrop,
		}, new(atomic.Int32))
		d.EXPECT().DialStream(mock.Anything, mock.Anything).Return(st, nil).Once()
		d.EXPECT().DialStream(mock.Anything, mock.Anything).Return(nil, control.ErrBadRequest).Once()
		s := subscribe(t, d, backoff(3))
		assert.Equal(t, control.EventReset, next(t, s).Kind)
		assert.Equal(t, control.EventDisconnected, next(t, s).Kind)
		_, err := s.Next(context.Background())
		assert.ErrorIs(t, err, control.ErrBadRequest)
		assert.NotErrorIs(t, err, control.ErrReconnect)
		_, err = s.Next(context.Background())
		assert.ErrorIs(t, err, control.ErrBadRequest)
	})
}

func TestSubscribeReconnectCloseDuringBackoff(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		d := scripted(t, "reconnect.jsonl")
		s := subscribe(t, d, backoff(3))
		for range 3 {
			next(t, s)
		}
		go func() {
			time.Sleep(50 * time.Millisecond)
			_ = s.Close()
		}()
		_, err := s.Next(context.Background())
		assert.ErrorIs(t, err, control.ErrClosed)
		d.AssertNumberOfCalls(t, "DialStream", 1)
		_, err = s.Next(context.Background())
		assert.ErrorIs(t, err, control.ErrClosed)
		d.AssertNumberOfCalls(t, "DialStream", 1)
	})
}

// longLived returns a dialer whose every stream sends a reset, stays quiet for
// lifetime, then drops.
func longLived(t *testing.T, lifetime time.Duration, dials *atomic.Int32) *controlmocks.MockStreamDialer {
	t.Helper()
	d := controlmocks.NewMockStreamDialer(t)
	d.EXPECT().DialStream(mock.Anything, mock.Anything).RunAndReturn(
		func(context.Context, string) (control.Stream, error) {
			dials.Add(1)
			sent := false
			st := controlmocks.NewMockStream(t)
			st.EXPECT().Next(mock.Anything, mock.Anything).RunAndReturn(
				func(_ context.Context, l *control.EventLine) error {
					if !sent {
						sent = true
						*l = control.EventLine{State: append(l.State[:0], `{"output":"H"}`...)}
						l.Event, l.Rev, l.Reset = "state", 1, true
						return nil
					}
					time.Sleep(lifetime)
					return io.EOF
				}).Maybe()
			st.EXPECT().Close().Return(nil).Maybe()
			return st, nil
		}).Maybe()
	return d
}

func TestSubscribeLongLivedConnectionClearsBudget(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var dials atomic.Int32
		s := subscribe(t, longLived(t, 400*time.Millisecond, &dials), backoff(3))
		for i := range 15 { // far more cycles than the budget of 3
			ev, err := s.Next(context.Background())
			require.NoError(t, err, "cycle %d", i)
			assert.Equal(t, control.EventReset, ev.Kind)
			ev, err = s.Next(context.Background())
			require.NoError(t, err, "cycle %d", i)
			assert.Equal(t, control.EventDisconnected, ev.Kind)
		}
		assert.EqualValues(t, 15, dials.Load())
	})
}

func TestSubscribeShortLivedConnectionsExhaustBudget(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var dials atomic.Int32
		s := subscribe(t, longLived(t, 399*time.Millisecond, &dials), backoff(3))
		var err error
		for err == nil {
			_, err = s.Next(context.Background())
		}
		assert.ErrorIs(t, err, control.ErrReconnect)
		assert.ErrorIs(t, err, io.EOF)
		assert.EqualValues(t, 4, dials.Load())
	})
}
