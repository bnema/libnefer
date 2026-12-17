package control_test

import (
	"context"
	"encoding/json"
	"io"
	"path/filepath"
	"sync"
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

// scripted returns a dialer replaying the connections of a stream fixture.
// Once they are used up, DialStream returns ErrBusy. Dials are optional
// (a fixture may hold connections a test never reaches); tests assert the
// number of calls where it matters.
func scripted(t *testing.T, file string) *controlmocks.MockStreamDialer {
	t.Helper()
	return scriptedCount(t, file, new(atomic.Int32))
}

// scriptedCount is scripted and counts the Close calls of its streams.
func scriptedCount(t *testing.T, file string, closes *atomic.Int32) *controlmocks.MockStreamDialer {
	t.Helper()
	conns, err := controltest.ReadStreamScript(filepath.Join("testdata", "stream", file))
	require.NoError(t, err)
	d := controlmocks.NewMockStreamDialer(t)
	var mu sync.Mutex
	d.EXPECT().DialStream(mock.Anything, mock.Anything).RunAndReturn(
		func(context.Context, string) (control.Stream, error) {
			mu.Lock()
			defer mu.Unlock()
			if len(conns) == 0 {
				return nil, control.ErrBusy
			}
			c := conns[0]
			conns = conns[1:]
			var rep control.Reply
			if err := json.Unmarshal(c.Reply, &rep); err != nil {
				return nil, err
			}
			if !rep.OK {
				return nil, rep.Err()
			}
			return scriptedStream(t, c, closes), nil
		}).Maybe()
	return d
}

func scriptedStream(t *testing.T, c controltest.StreamConn, closes *atomic.Int32) *controlmocks.MockStream {
	t.Helper()
	var (
		mu     sync.Mutex
		lines  = c.Lines
		closed = make(chan struct{})
		once   sync.Once
	)
	st := controlmocks.NewMockStream(t)
	st.EXPECT().Next(mock.Anything, mock.Anything).RunAndReturn(
		func(ctx context.Context, line *control.EventLine) error {
			mu.Lock()
			if len(lines) > 0 {
				b := lines[0]
				lines = lines[1:]
				mu.Unlock()
				*line = control.EventLine{State: line.State[:0]}
				return json.Unmarshal(b, line)
			}
			mu.Unlock()
			if c.End == controltest.StreamDrop {
				return io.EOF
			}
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-closed:
				return control.ErrClosed
			}
		}).Maybe()
	st.EXPECT().Close().RunAndReturn(func() error {
		closes.Add(1)
		once.Do(func() { close(closed) })
		return nil
	}).Maybe()
	return st
}

func subscribe(t *testing.T, d control.StreamDialer, opts ...control.Option) *control.Subscription {
	t.Helper()
	opts = append([]control.Option{control.WithRuntimeDir(runtimeDir(t, "demo"))}, opts...)
	s, err := control.Subscribe(context.Background(), d, "demo", opts...)
	require.NoError(t, err)
	t.Cleanup(func() { _ = s.Close() })
	return s
}

func TestSubscribeGaps(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := subscribe(t, scripted(t, "gaps.jsonl"))
		ctx := context.Background()

		ev, err := s.Next(ctx)
		require.NoError(t, err)
		assert.Equal(t, control.EventReset, ev.Kind)
		assert.EqualValues(t, 3, ev.Rev)
		assert.False(t, ev.Restarted)

		ev, err = s.Next(ctx)
		require.NoError(t, err)
		assert.Equal(t, control.EventState, ev.Kind)
		assert.EqualValues(t, 4, ev.Rev)
		assert.EqualValues(t, 3, ev.Prev)
		assert.Equal(t, control.ChangeFocus|control.ChangeWindow, ev.Changed)
		assert.EqualValues(t, 0, ev.Skipped())
		assert.EqualValues(t, 1, ev.State.FocusedID())

		// The unknown "hint" line is skipped.
		ev, err = s.Next(ctx)
		require.NoError(t, err)
		assert.Equal(t, control.EventState, ev.Kind)
		assert.EqualValues(t, 9, ev.Rev)
		assert.EqualValues(t, 4, ev.Prev)
		assert.Equal(t, control.ChangeWorkspace|control.ChangeGeometry|control.ChangeOther, ev.Changed)
		assert.EqualValues(t, 4, ev.Skipped())
		require.Len(t, ev.State.Windows, 1)
		assert.Equal(t, 2, ev.State.Windows[0].Workspace)

		tctx, cancel := context.WithTimeout(ctx, time.Second)
		defer cancel()
		_, err = s.Next(tctx)
		assert.ErrorIs(t, err, context.DeadlineExceeded)

		go func() {
			time.Sleep(time.Second)
			_ = s.Close()
		}()
		_, err = s.Next(ctx)
		assert.ErrorIs(t, err, control.ErrClosed)
		_, err = s.Next(ctx)
		assert.ErrorIs(t, err, control.ErrClosed)
		assert.NoError(t, s.Close())
	})
}

func TestSubscribeLocked(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := subscribe(t, scripted(t, "locked.jsonl"))
		ctx := context.Background()
		want := []struct {
			kind control.EventKind
			rev  uint64
		}{
			{control.EventReset, 5}, {control.EventLocked, 0},
			{control.EventReset, 6}, {control.EventState, 7},
		}
		for _, w := range want {
			ev, err := s.Next(ctx)
			require.NoError(t, err)
			assert.Equal(t, w.kind, ev.Kind)
			assert.Equal(t, w.rev, ev.Rev)
			assert.False(t, ev.Restarted)
		}
	})
}

func TestSubscribeEnd(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		d := scripted(t, "end.jsonl")
		s := subscribe(t, d)
		ctx := context.Background()
		ev, err := s.Next(ctx)
		require.NoError(t, err)
		assert.Equal(t, control.EventReset, ev.Kind)
		ev, err = s.Next(ctx)
		require.NoError(t, err)
		assert.Equal(t, control.EventEnd, ev.Kind)
		assert.ErrorIs(t, ev.Err, control.ErrForbidden)
		_, err = s.Next(ctx)
		assert.ErrorIs(t, err, control.ErrForbidden)
		d.AssertNumberOfCalls(t, "DialStream", 1)
	})
}

func TestSubscribeForbidden(t *testing.T) {
	_, err := control.Subscribe(context.Background(), scripted(t, "forbidden.jsonl"), "demo",
		control.WithRuntimeDir(runtimeDir(t, "demo")))
	assert.ErrorIs(t, err, control.ErrForbidden)
}

func TestSubscribeValidation(t *testing.T) {
	dir := runtimeDir(t, "demo")
	for name, o := range map[string]control.Option{
		"zero initial": control.WithBackoff(0, time.Second, 1),
		"max<initial":  control.WithBackoff(time.Second, time.Millisecond, 1),
		"negative":     control.WithBackoff(time.Millisecond, time.Second, -1),
	} {
		t.Run(name, func(t *testing.T) {
			d := controlmocks.NewMockStreamDialer(t) // any dial fails the test
			_, err := control.Subscribe(context.Background(), d, "demo", control.WithRuntimeDir(dir), o)
			assert.ErrorIs(t, err, control.ErrInvalidArgument)
		})
	}
	d := controlmocks.NewMockStreamDialer(t)
	_, err := control.Subscribe(context.Background(), d, "Bad ID", control.WithRuntimeDir(dir))
	assert.ErrorIs(t, err, control.ErrInvalidArgument)
	_, err = control.Subscribe(context.Background(), d, "other", control.WithRuntimeDir(dir))
	assert.ErrorIs(t, err, control.ErrSessionNotFound)
}

// inlineStream returns a dialer whose stream yields the given raw lines, then
// blocks until closed.
func inlineStream(t *testing.T, lines ...string) *controlmocks.MockStreamDialer {
	t.Helper()
	conn := controltest.StreamConn{End: controltest.StreamHold}
	for _, l := range lines {
		conn.Lines = append(conn.Lines, []byte(l))
	}
	d := controlmocks.NewMockStreamDialer(t)
	d.EXPECT().DialStream(mock.Anything, mock.Anything).
		Return(scriptedStream(t, conn, new(atomic.Int32)), nil).Once()
	return d
}

func TestSubscribeRejectsNullState(t *testing.T) {
	const reset = `{"event":"state","rev":1,"reset":true,"state":{"output":"H"}}`
	for name, tc := range map[string][]string{
		"reset null":      {`{"event":"state","rev":1,"reset":true,"state":null}`},
		"reset missing":   {`{"event":"state","rev":1,"reset":true}`},
		"reset spaced":    {`{"event":"state","rev":1,"reset":true,"state": null }`},
		"state null":      {reset, `{"event":"state","rev":2,"prev":1,"changed":[],"state":null}`},
		"state missing":   {reset, `{"event":"state","rev":2,"prev":1,"changed":[]}`},
		"state null+newl": {reset, "{\"event\":\"state\",\"rev\":2,\"prev\":1,\"state\":\n null\n}"},
	} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				s := subscribe(t, inlineStream(t, tc...), control.WithBackoff(time.Millisecond, time.Millisecond, 0))
				var ev control.Event
				for range len(tc) {
					ev = next(t, s)
				}
				assert.Equal(t, control.EventDisconnected, ev.Kind)
				assert.ErrorIs(t, ev.Err, control.ErrProtocol)
				assert.Contains(t, ev.Err.Error(), "without state")
				_, _, fresh := s.Current()
				assert.False(t, fresh)
			})
		})
	}
}

func TestSubscribeInput(t *testing.T) {
	ctx := context.Background()
	s := subscribe(t, scripted(t, "input.jsonl"))
	reset, err := s.Next(ctx)
	require.NoError(t, err)
	require.Equal(t, control.EventReset, reset.Kind)

	input, err := s.Next(ctx)
	require.NoError(t, err)
	assert.Equal(t, control.Event{Kind: control.EventInput}, input)
	assert.Equal(t, "input", input.Kind.String())
	state, rev, fresh := s.Current()
	assert.Equal(t, reset.State, state)
	assert.Equal(t, reset.Rev, rev)
	assert.True(t, fresh)

	next, err := s.Next(ctx)
	require.NoError(t, err)
	assert.Equal(t, control.EventState, next.Kind)
	assert.EqualValues(t, 4, next.Rev)
	assert.Equal(t, reset.Rev, next.Prev)
}

func TestWaitRevSkipsInput(t *testing.T) {
	s := subscribe(t, scripted(t, "input.jsonl"))
	ctx := context.Background()
	reset, err := s.Next(ctx)
	require.NoError(t, err)
	require.Equal(t, control.EventReset, reset.Kind)

	ev, err := s.WaitRev(ctx, 4)
	require.NoError(t, err)
	assert.Equal(t, control.EventState, ev.Kind)
	assert.EqualValues(t, 4, ev.Rev)
}

func TestHelloEvents(t *testing.T) {
	var rep control.Reply
	require.NoError(t, json.Unmarshal([]byte(`{"id":1,"ok":true,"v":1}`), &rep))
	assert.Nil(t, rep.Hello().Events)

	require.NoError(t, json.Unmarshal([]byte(`{"id":1,"ok":true,"v":1,"events":["state","locked","end","input"]}`), &rep))
	want := []string{"state", "locked", "end", "input"}
	h := rep.Hello()
	require.Equal(t, want, h.Events)
	h.Events[0] = "changed"
	assert.Equal(t, want, rep.Events)
}
