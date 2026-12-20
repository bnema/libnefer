package unixsock_test

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"bnema.dev/libnefer/control"
	"bnema.dev/libnefer/control/controltest"
	"bnema.dev/libnefer/control/unixsock"
)

func streamSub(t *testing.T, file string, attempts int) (*controltest.Server, *control.Subscription) {
	t.Helper()
	s := controltest.NewServer(t, "demo")
	s.ReplayStream(filepath.Join("..", "testdata", "stream", file))
	sub, err := unixsock.Subscribe(ctxFor(t, 10*time.Second), "demo",
		control.WithRuntimeDir(s.RuntimeDir()),
		control.WithBackoff(time.Millisecond, 4*time.Millisecond, attempts))
	require.NoError(t, err)
	t.Cleanup(func() { _ = sub.Close() })
	return s, sub
}

func ctxFor(t *testing.T, d time.Duration) context.Context {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), d)
	t.Cleanup(cancel)
	return ctx
}

func nextEv(t *testing.T, sub *control.Subscription) control.Event {
	t.Helper()
	ev, err := sub.Next(ctxFor(t, 10*time.Second))
	require.NoError(t, err)
	return ev
}

// onlySubscribes checks that the server received n requests, all subscribe.
func onlySubscribes(t *testing.T, s *controltest.Server, n int) {
	t.Helper()
	raw := s.RawRequests()
	require.Len(t, raw, n)
	for _, l := range raw {
		assert.JSONEq(t, `{"id":1,"op":"subscribe"}`, string(l))
	}
}

func TestStreamContractGaps(t *testing.T) {
	s, sub := streamSub(t, "gaps.jsonl", 3)
	ev := nextEv(t, sub)
	assert.Equal(t, control.EventReset, ev.Kind)
	assert.EqualValues(t, 3, ev.Rev)
	ev = nextEv(t, sub)
	assert.Equal(t, control.EventState, ev.Kind)
	assert.EqualValues(t, 4, ev.Rev)
	assert.Equal(t, control.ChangeFocus|control.ChangeWindow, ev.Changed)
	assert.EqualValues(t, 0, ev.Skipped())
	ev = nextEv(t, sub)
	assert.EqualValues(t, 9, ev.Rev)
	assert.EqualValues(t, 4, ev.Skipped())
	assert.Equal(t, control.ChangeWorkspace|control.ChangeGeometry|control.ChangeOther, ev.Changed)
	require.Len(t, ev.State.Windows, 1)
	assert.Equal(t, 2, ev.State.Windows[0].Workspace)

	for range 2 { // the stream stays intact after a timeout
		_, err := sub.Next(ctxFor(t, 50*time.Millisecond))
		assert.ErrorIs(t, err, context.DeadlineExceeded)
	}
	onlySubscribes(t, s, 1)
}

func TestStreamContractInputSource(t *testing.T) {
	_, sub := streamSub(t, "input-source.jsonl", 0)
	require.Equal(t, control.EventReset, nextEv(t, sub).Kind)
	for _, tc := range []struct {
		name    string
		virtual bool
	}{
		{"virtual", true},
		{"absent after virtual", false},
		{"explicit false", false},
		{"virtual with unknown field", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, control.Event{Kind: control.EventInput, Virtual: tc.virtual}, nextEv(t, sub))
		})
	}
}

func TestStreamContractLocked(t *testing.T) {
	_, sub := streamSub(t, "locked.jsonl", 3)
	for _, w := range []struct {
		kind control.EventKind
		rev  uint64
	}{
		{control.EventReset, 5}, {control.EventLocked, 0},
		{control.EventReset, 6}, {control.EventState, 7},
	} {
		ev := nextEv(t, sub)
		assert.Equal(t, w.kind, ev.Kind)
		assert.Equal(t, w.rev, ev.Rev)
		assert.False(t, ev.Restarted)
	}
}

func TestStreamContractReconnect(t *testing.T) {
	s, sub := streamSub(t, "reconnect.jsonl", 3)
	type want struct {
		kind control.EventKind
		rev  uint64
	}
	for _, w := range []want{
		{control.EventReset, 3}, {control.EventState, 4}, {control.EventDisconnected, 0},
		{control.EventReset, 4}, {control.EventState, 6}, {control.EventDisconnected, 0},
		{control.EventReset, 2},
	} {
		ev := nextEv(t, sub)
		assert.Equal(t, w.kind, ev.Kind)
		assert.Equal(t, w.rev, ev.Rev)
		if ev.Kind == control.EventReset {
			assert.Equal(t, w.rev == 2, ev.Restarted)
		}
	}
	onlySubscribes(t, s, 4) // recovery never replays anything but subscribe
}

func TestStreamContractEnd(t *testing.T) {
	s, sub := streamSub(t, "end.jsonl", 3)
	assert.Equal(t, control.EventReset, nextEv(t, sub).Kind)
	ev := nextEv(t, sub)
	assert.Equal(t, control.EventEnd, ev.Kind)
	assert.ErrorIs(t, ev.Err, control.ErrForbidden)
	_, err := sub.Next(ctxFor(t, 10*time.Second))
	assert.ErrorIs(t, err, control.ErrForbidden)
	onlySubscribes(t, s, 1)
}

func TestStreamContractProtocol(t *testing.T) {
	s := controltest.NewServer(t, "demo")
	s.ReplayStream(filepath.Join("..", "testdata", "stream", "protocol.jsonl"))
	sub, err := unixsock.Subscribe(ctxFor(t, 10*time.Second), "demo",
		control.WithRuntimeDir(s.RuntimeDir()),
		control.WithBackoff(time.Millisecond, 4*time.Millisecond, 5))
	require.NoError(t, err)
	t.Cleanup(func() { _ = sub.Close() })

	assert.EqualValues(t, 3, nextEv(t, sub).Rev) // reset
	for i, k := range []control.EventKind{
		control.EventDisconnected, control.EventReset, control.EventDisconnected, control.EventDisconnected,
		control.EventReset, control.EventState,
	} {
		ev := nextEv(t, sub)
		assert.Equal(t, k, ev.Kind, "event %d", i)
		if k == control.EventDisconnected {
			assert.ErrorIs(t, ev.Err, control.ErrProtocol, "event %d", i)
		}
		if k == control.EventReset {
			assert.False(t, ev.Restarted)
		}
	}
	_, rev, fresh := sub.Current()
	assert.EqualValues(t, 8, rev)
	assert.True(t, fresh)
	onlySubscribes(t, s, 4)
}

func TestStreamContractProtocolLoop(t *testing.T) {
	s, sub := streamSub(t, "protocol-loop.jsonl", 3)
	var err error
	for err == nil {
		_, err = sub.Next(ctxFor(t, 10*time.Second))
	}
	assert.ErrorIs(t, err, control.ErrReconnect)
	assert.ErrorIs(t, err, control.ErrProtocol)
	onlySubscribes(t, s, 4)
}

func TestStreamContractCorrelation(t *testing.T) {
	s, sub := streamSub(t, "gaps.jsonl", 3)
	s.Handle(control.OpDo, func(control.Request) control.Reply {
		return control.Reply{OK: true, Done: control.Committed, Rev: 4}
	})
	c := dial(t, s, "demo")
	rep, err := c.Do(ctxFor(t, 10*time.Second), "focus-workspace 2")
	require.NoError(t, err)
	require.EqualValues(t, 4, rep.Rev)

	ev, err := sub.WaitRev(ctxFor(t, 10*time.Second), rep.Rev)
	require.NoError(t, err)
	assert.Equal(t, control.EventState, ev.Kind)
	assert.GreaterOrEqual(t, ev.Rev, rep.Rev)
}
