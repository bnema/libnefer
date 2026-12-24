//go:build e2e && unix

package headless

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
	"testing"
	"time"

	"bnema.dev/libnefer/control"
	"bnema.dev/libnefer/session"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func requireTools(t *testing.T, tools ...string) string {
	t.Helper()
	bin, err := session.ResolveBin()
	if err != nil {
		t.Skip("neferwl not found: " + err.Error())
	}
	for _, tool := range tools {
		if _, err := exec.LookPath(tool); err != nil {
			t.Skip(tool + " not found")
		}
	}
	return bin
}

// start starts an isolated session for a test that needs foot and nvim.
func start(t *testing.T) (context.Context, *session.Session, *control.Client) {
	t.Helper()
	return startWith(t, "foot", "nvim")
}

// startWith starts an isolated session, skipping when a tool is missing.
func startWith(t *testing.T, tools ...string) (context.Context, *session.Session, *control.Client) {
	t.Helper()
	bin := requireTools(t, tools...)
	for _, key := range []string{"XDG_RUNTIME_DIR", "XDG_STATE_HOME", "XDG_CONFIG_HOME", "XDG_CACHE_HOME", "HOME"} {
		t.Setenv(key, t.TempDir())
	}
	t.Setenv("WAYLAND_DISPLAY", "")
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	t.Cleanup(cancel)
	s, err := session.Start(ctx, session.Options{Bin: bin})
	require.NoError(t, err)
	t.Cleanup(func() { _ = s.Close() })
	c, err := s.Dial(ctx)
	require.NoError(t, err)
	t.Cleanup(func() { _ = c.Close() })
	return ctx, s, c
}

func assertGone(t *testing.T, s *session.Session) {
	t.Helper()
	assert.NoDirExists(t, filepath.Join(s.RuntimeDir, "neferwl", "sessions", s.ID))
	assert.NoDirExists(t, s.Root)
}

func TestProofSuccess(t *testing.T) {
	ctx, s, c := start(t)
	const marker = "hello from libnefer"
	p, err := RunProof(ctx, c, s, marker)
	require.NoError(t, err)
	assert.Equal(t, marker+"\n", p.Saved)
	assert.GreaterOrEqual(t, p.Colours, MinColours)
	assert.Greater(t, p.Colours, p.BaselineColours)
	if rt := os.Getenv("XDG_RUNTIME_DIR"); rt != "" {
		assert.NoDirExists(t, filepath.Join(rt, "neferwl", "sessions", s.ID))
	}
	require.NoError(t, s.Close())
	assertGone(t, s)
}

func TestProofTimeout(t *testing.T) {
	ctx, s, c := start(t)
	_, err := c.Do(ctx, "spawn --mark nvh-missing /nonexistent/nvh-bin",
		control.WithUntil(control.WindowMappedMark("nvh-missing")), control.Timeout(2*time.Second))
	assert.ErrorIs(t, err, control.ErrTimeout)
	require.NoError(t, s.Close())
	assertGone(t, s)
}

func TestProofInjectedFailure(t *testing.T) {
	ctx, s, c := start(t)
	ed, err := OpenEditor(ctx, c, s, "nvh-ed", filepath.Join(s.Root, "proof.txt"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = ed.Close() })
	pid, err := s.PID(ctx)
	require.NoError(t, err)
	require.Greater(t, pid, 1)
	require.NoError(t, syscall.Kill(pid, syscall.SIGKILL))
	_, err = c.State(ctx)
	assert.Error(t, err)
	assert.NoError(t, s.Close())
	assertGone(t, s)
}
