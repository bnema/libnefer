//go:build e2e && unix

package headless

import (
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"bnema.dev/libnefer/control"
	"bnema.dev/libnefer/control/unixsock"
)

// agentWorkspace returns the workspace of the window marked "agent".
func agentWorkspace(st control.State) (int, bool) {
	for _, w := range st.Windows {
		if slices.Contains(w.Marks, "agent") {
			return w.Workspace, true
		}
	}
	return 0, false
}

func TestSubscribeLive(t *testing.T) {
	ctx, s, c := start(t)
	sub, err := unixsock.Subscribe(ctx, s.ID, control.WithRuntimeDir(s.RuntimeDir))
	if errors.Is(err, control.ErrBadRequest) {
		t.Skip("neferwl lacks subscribe")
	}
	require.NoError(t, err)
	defer func() { _ = sub.Close() }() // runs before the session cleanup

	ev, err := sub.Next(ctx)
	require.NoError(t, err)
	require.Equal(t, control.EventReset, ev.Kind)
	require.Greater(t, ev.Rev, uint64(0))

	rep, err := c.Do(ctx, "spawn --mark agent foot",
		control.WithUntil(control.WindowMappedMark("agent")), control.Timeout(20*time.Second))
	require.NoError(t, err)
	require.Greater(t, rep.Rev, uint64(0))
	ev, err = sub.WaitRev(ctx, rep.Rev)
	require.NoError(t, err)
	assert.GreaterOrEqual(t, ev.Rev, rep.Rev)
	_, ok := agentWorkspace(ev.State)
	assert.True(t, ok, "a window holds the agent mark")

	rep2, err := c.Do(ctx, "move-window-to-workspace 2",
		control.Target("agent"), control.Wait(control.Committed))
	require.NoError(t, err)
	require.Greater(t, rep2.Rev, rep.Rev)

	var changed control.Changes
	last := ev
	for last.Rev < rep2.Rev {
		next, err := sub.Next(ctx)
		require.NoError(t, err)
		switch next.Kind {
		case control.EventState:
			assert.Equal(t, last.Rev, next.Prev, "prev chain")
			changed |= next.Changed
		case control.EventReset:
			t.Fatalf("unexpected reset at rev %d", next.Rev)
		default:
			t.Fatalf("unexpected %v", next.Kind)
		}
		last = next
	}
	assert.True(t, changed.Has(control.ChangeWorkspace), "changed = %q", changed)
	ws, ok := agentWorkspace(last.State)
	require.True(t, ok)
	assert.Equal(t, 2, ws)
}
