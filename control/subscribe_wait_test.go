package control_test

import (
	"context"
	"fmt"
	"io"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"

	"bnema.dev/libnefer/control"
	controlmocks "bnema.dev/libnefer/internal/mocks/control"
)

func TestSubscriptionWaitRevGaps(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := subscribe(t, scripted(t, "gaps.jsonl"))
		ctx := context.Background()

		_, rev, fresh := s.Current()
		assert.EqualValues(t, 0, rev)
		assert.False(t, fresh)

		ev, err := s.WaitRev(ctx, 4)
		require.NoError(t, err)
		assert.Equal(t, control.EventState, ev.Kind)
		assert.EqualValues(t, 4, ev.Rev)

		dead, cancel := context.WithCancel(ctx)
		cancel()
		ev, err = s.WaitRev(dead, 3) // cached, no read, ctx not consulted
		require.NoError(t, err)
		assert.EqualValues(t, 4, ev.Rev)

		ev, err = s.WaitRev(ctx, 5)
		require.NoError(t, err)
		assert.EqualValues(t, 9, ev.Rev)

		tctx, cancel2 := context.WithTimeout(ctx, time.Second)
		defer cancel2()
		_, err = s.WaitRev(tctx, 10)
		assert.ErrorIs(t, err, context.DeadlineExceeded)

		_, err = s.WaitRev(ctx, 0)
		assert.ErrorIs(t, err, control.ErrInvalidArgument)

		st, rev, fresh := s.Current()
		assert.EqualValues(t, 9, rev)
		assert.True(t, fresh)
		assert.Len(t, st.Windows, 1)
	})
}

func TestSubscriptionWaitRevLocked(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := subscribe(t, scripted(t, "locked.jsonl"))
		ctx := context.Background()
		ev, err := s.WaitRev(ctx, 6)
		assert.Equal(t, control.EventLocked, ev.Kind)
		assert.ErrorIs(t, err, control.ErrStale)
		_, rev, fresh := s.Current()
		assert.EqualValues(t, 5, rev)
		assert.False(t, fresh)
		ev, err = s.WaitRev(ctx, 6)
		require.NoError(t, err)
		assert.Equal(t, control.EventReset, ev.Kind)
		assert.EqualValues(t, 6, ev.Rev)
	})
}

func TestSubscriptionWaitRevReconnect(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := subscribe(t, scripted(t, "reconnect.jsonl"), backoff(3))
		ctx := context.Background()

		ev, err := s.WaitRev(ctx, 5)
		assert.Equal(t, control.EventDisconnected, ev.Kind)
		assert.ErrorIs(t, err, control.ErrStale)
		assert.ErrorIs(t, err, io.EOF)
		_, rev, fresh := s.Current()
		assert.EqualValues(t, 4, rev)
		assert.False(t, fresh)

		ev, err = s.WaitRev(ctx, 5)
		require.NoError(t, err)
		assert.Equal(t, control.EventState, ev.Kind)
		assert.EqualValues(t, 6, ev.Rev)

		ev, err = s.WaitRev(ctx, 7)
		assert.Equal(t, control.EventDisconnected, ev.Kind)
		assert.ErrorIs(t, err, control.ErrStale)

		ev, err = s.WaitRev(ctx, 7)
		assert.Equal(t, control.EventReset, ev.Kind)
		assert.EqualValues(t, 2, ev.Rev)
		assert.True(t, ev.Restarted)
		assert.ErrorIs(t, err, control.ErrStale)
	})
}

func TestSubscriptionWaitRevEnd(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := subscribe(t, scripted(t, "end.jsonl"))
		ev, err := s.WaitRev(context.Background(), 2)
		assert.Equal(t, control.EventEnd, ev.Kind)
		assert.ErrorIs(t, err, control.ErrForbidden)
	})
}

// bigState builds a state with 4 outputs, 30 windows and 4 workspaces.
func bigState() string {
	var b strings.Builder
	b.WriteString(`{"output":"DP-1","mode":"","help":false,"stash_scope":"workspace","outputs":[`)
	for i := range 4 {
		if i > 0 {
			b.WriteByte(',')
		}
		fmt.Fprintf(&b, `{"name":"DP-%d","active":1,"count":4,"workspace":"%d","workspace_id":"ws-%d"}`, i, i+1, i)
	}
	b.WriteString(`],"window":null,"windows":[`)
	for i := range 30 {
		if i > 0 {
			b.WriteByte(',')
		}
		fmt.Fprintf(&b, `{"id":%d,"app_id":"app.example.number%d","pid":%d,"output":"DP-%d","workspace":%d,"workspace_id":"ws-%d","visible":true,"sandbox":"","content_type":"none","xwayland":false,"idle_inhibit":false,"shortcuts_inhibited":false,"pointer_constraint":"","floating":false,"fullscreen":false,"stash_index":0,"stash_count":0,"column":%d,"row":0,"hidden":false,"marks":["m%d"]}`,
			i+1, i, 1000+i, i%4, i%4+1, i%4, i, i)
	}
	b.WriteString(`],"workspaces":[`)
	for i := range 4 {
		if i > 0 {
			b.WriteByte(',')
		}
		fmt.Fprintf(&b, `{"id":"ws-%d","number":%d,"name":"w%d","output":"DP-%d","visible":true,"focused":%d}`, i, i+1, i, i, i+1)
	}
	b.WriteString(`]}`)
	return b.String()
}

// nextAllocsGate pins the allocations of one Subscription.Next on a realistic
// state line (4 outputs, 30 windows, 4 workspaces; 11620 bytes). Measured: 139,
// of which about 43 are the testify mock's own bookkeeping; gate = 139 + 10%,
// rounded up. A full State is decoded per event (json.Unmarshal).
const nextAllocsGate = 153

func TestSubscriptionNextAllocations(t *testing.T) {
	if raceEnabled {
		t.Skip("the race detector changes allocation counts")
	}
	raw := []byte(bigState())
	var rev uint64
	st := controlmocks.NewMockStream(t)
	st.EXPECT().Next(mock.Anything, mock.Anything).RunAndReturn(
		func(_ context.Context, l *control.EventLine) error {
			*l = control.EventLine{State: append(l.State[:0], raw...)}
			l.Event, l.Rev = "state", rev+1
			if rev == 0 {
				l.Reset = true
			} else {
				l.Prev = rev
				l.Changed = control.ChangeWindow
			}
			rev++
			return nil
		}).Maybe()
	st.EXPECT().Close().Return(nil).Maybe()
	d := controlmocks.NewMockStreamDialer(t)
	d.EXPECT().DialStream(mock.Anything, mock.Anything).Return(st, nil).Once()
	s := subscribe(t, d)
	ctx := context.Background()
	ev, err := s.Next(ctx) // reset; warms the line buffer
	require.NoError(t, err)
	require.Len(t, ev.State.Windows, 30)

	var failed atomic.Bool
	n := testing.AllocsPerRun(50, func() {
		ev, err := s.Next(ctx)
		if err != nil || ev.Kind != control.EventState {
			failed.Store(true)
		}
	})
	require.False(t, failed.Load())
	t.Logf("allocs per Next (4 outputs, 30 windows, %d raw bytes): %v", len(raw), n)
	assert.LessOrEqual(t, n, float64(nextAllocsGate))
}
