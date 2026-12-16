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
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func requireTools(t *testing.T) string {
	t.Helper()
	bin, err := ResolveBin()
	if err != nil {
		t.Skip("neferwl not found: " + err.Error())
	}
	for _, tool := range []string{"foot", "nvim"} {
		if _, err := exec.LookPath(tool); err != nil {
			t.Skip(tool + " not found")
		}
	}
	return bin
}

func start(t *testing.T) (context.Context, *Session, *control.Client) {
	t.Helper()
	bin := requireTools(t)
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	t.Cleanup(cancel)
	s, err := Start(ctx, Options{Bin: bin})
	require.NoError(t, err)
	t.Cleanup(func() { _ = s.Close() })
	c, err := s.Dial(ctx)
	require.NoError(t, err)
	t.Cleanup(func() { _ = c.Close() })
	return ctx, s, c
}

func assertGone(t *testing.T, s *Session) {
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
	assert.GreaterOrEqual(t, p.Colours, 32)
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
	_, err := OpenEditor(ctx, c, s, "nvh-ed", filepath.Join(s.Root, "proof.txt"))
	require.NoError(t, err)
	pid, err := s.PID(ctx)
	require.NoError(t, err)
	require.Greater(t, pid, 1)
	require.NoError(t, syscall.Kill(pid, syscall.SIGKILL))
	_, err = c.State(ctx)
	assert.Error(t, err)
	assert.NoError(t, s.Close())
	assertGone(t, s)
}
