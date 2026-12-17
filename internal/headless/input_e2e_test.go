//go:build e2e && unix

package headless

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"bnema.dev/libnefer/control"
	"bnema.dev/libnefer/control/unixsock"
	"bnema.dev/libnefer/session"
)

// waylandSocket returns the name of the session's only Wayland socket.
func waylandSocket(t *testing.T, s *session.Session) string {
	t.Helper()
	matches, err := filepath.Glob(filepath.Join(s.RuntimeDir, "wayland-*"))
	require.NoError(t, err)
	var socks []string
	for _, m := range matches {
		if !strings.HasSuffix(m, ".lock") {
			socks = append(socks, filepath.Base(m))
		}
	}
	require.Len(t, socks, 1, "wayland sockets in %s", s.RuntimeDir)
	return socks[0]
}

// windowByMark returns the window holding mark.
func windowByMark(st control.State, mark string) (control.Window, bool) {
	for _, w := range st.Windows {
		if slices.Contains(w.Marks, mark) {
			return w, true
		}
	}
	return control.Window{}, false
}

// workspaceID returns the stable ID of the workspace numbered n.
func workspaceID(st control.State, n int) (string, bool) {
	for _, w := range st.Workspaces {
		if w.Number == n {
			return w.ID, true
		}
	}
	return "", false
}

// nextEvent reads the next event within d; ok is false when d elapsed.
func nextEvent(ctx context.Context, t *testing.T, sub *control.Subscription, d time.Duration) (control.Event, bool) {
	t.Helper()
	ectx, cancel := context.WithTimeout(ctx, d)
	defer cancel()
	ev, err := sub.Next(ectx)
	if errors.Is(err, context.DeadlineExceeded) && ctx.Err() == nil {
		return control.Event{}, false
	}
	require.NoError(t, err)
	return ev, true
}

func TestInputEventLive(t *testing.T) {
	ctx, s, c := start(t)
	if !slices.Contains(c.Hello().Events, "input") {
		t.Skip("neferwl lacks input events")
	}
	sub, err := unixsock.Subscribe(ctx, s.ID, control.WithRuntimeDir(s.RuntimeDir))
	require.NoError(t, err)
	defer func() { _ = sub.Close() }() // runs before the session cleanup

	ev, err := sub.Next(ctx)
	require.NoError(t, err)
	require.Equal(t, control.EventReset, ev.Kind)

	// A window on workspace 1 makes workspace 2 exist.
	rep, err := c.Do(ctx, "spawn --mark nvh-target foot",
		control.WithUntil(control.WindowMappedMark("nvh-target")), control.Timeout(20*time.Second))
	require.NoError(t, err)
	target, ok := windowByMark(rep.State, "nvh-target")
	require.True(t, ok, "a window holds the nvh-target mark")
	require.NotZero(t, target.ID)
	require.Equal(t, 1, target.Workspace)

	// A control action produces state lines and no input event.
	first := rep.Rev
	rep, err = c.Do(ctx, "focus-workspace 2", control.Wait(control.Committed))
	require.NoError(t, err)
	require.Greater(t, rep.Rev, first)
	ev, err = sub.WaitRev(ctx, first)
	require.NoError(t, err)
	for last := ev.Rev; last < rep.Rev; {
		next, ok := nextEvent(ctx, t, sub, 5*time.Second)
		require.True(t, ok, "no state line up to rev %d", rep.Rev)
		require.NotEqual(t, control.EventInput, next.Kind, "control action produced input")
		require.Equal(t, control.EventState, next.Kind)
		last = next.Rev
	}
	require.Len(t, rep.State.Outputs, 1)
	assert.Equal(t, 2, rep.State.Outputs[0].Active, "active workspace")
	// Past the coalescing window (100 ms), no input event is pending.
	for {
		next, ok := nextEvent(ctx, t, sub, 300*time.Millisecond)
		if !ok {
			break
		}
		require.NotEqual(t, control.EventInput, next.Kind, "control action produced input")
	}

	// A Wayland virtual pointer produces an input event.
	bin, err := session.ResolveBin()
	require.NoError(t, err)
	cmd := exec.CommandContext(ctx, bin, "pointer", "abs", "0.5", "0.5")
	cmd.Env = []string{
		"PATH=" + os.Getenv("PATH"),
		"XDG_RUNTIME_DIR=" + s.RuntimeDir,
		"WAYLAND_DISPLAY=" + waylandSocket(t, s),
	}
	out, err := cmd.CombinedOutput()
	require.NoError(t, err, "neferwl pointer: %s", out)
	for {
		next, ok := nextEvent(ctx, t, sub, 2*time.Second)
		require.True(t, ok, "no input event within 2s")
		if next.Kind == control.EventInput {
			break
		}
		require.Equal(t, control.EventState, next.Kind)
	}

	// A window on workspace 2 makes workspace 3 exist.
	rep, err = c.Do(ctx, "spawn --mark nvh-other foot",
		control.WithUntil(control.WindowMappedMark("nvh-other")), control.Timeout(20*time.Second))
	require.NoError(t, err)
	other, ok := windowByMark(rep.State, "nvh-other")
	require.True(t, ok, "a window holds the nvh-other mark")
	require.Equal(t, 2, other.Workspace)
	require.Equal(t, other.ID, rep.State.FocusedID())
	dest, ok := workspaceID(rep.State, 3)
	require.True(t, ok, "workspace 3 exists")

	// TargetWindow moves the window with that ID, not the focused one.
	// Workspaces renumber when one empties, so compare stable IDs.
	rep, err = c.Do(ctx, "move-window-to-workspace 3",
		control.TargetWindow(target.ID), control.Wait(control.Committed))
	require.NoError(t, err)
	ev, err = sub.WaitRev(ctx, rep.Rev)
	require.NoError(t, err)
	for _, st := range []control.State{rep.State, ev.State} {
		moved, ok := windowByMark(st, "nvh-target")
		require.True(t, ok)
		assert.Equal(t, target.ID, moved.ID)
		assert.Equal(t, dest, moved.WorkspaceID, "target window moved")
		stayed, ok := windowByMark(st, "nvh-other")
		require.True(t, ok)
		assert.Equal(t, other.WorkspaceID, stayed.WorkspaceID, "focused window stayed")
	}
}
