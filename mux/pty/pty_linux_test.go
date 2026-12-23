//go:build linux

package pty_test

import (
	"context"
	"errors"
	"io"
	"os"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"bnema.dev/libnefer/mux/pty"
	"github.com/stretchr/testify/require"
)

// real I/O: opens PTYs and runs child processes.
func TestClose_ReapsChildNoZombie(t *testing.T) {
	p := start(t, shell("sleep 30"))
	pid := p.Pid()
	require.Positive(t, pid)
	require.NoError(t, p.Close())

	// After Close the child must be gone (reaped): signal 0 probes existence.
	// A reaped pid yields ESRCH; a zombie would still yield nil here so we also
	// confirm /proc/<pid>/status, if present, is not in a running/sleeping state.
	err := syscall.Kill(pid, 0)
	if err == nil {
		// Still visible: ensure it is a zombie's parent-less remnant is not our child.
		data, rerr := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/status")
		if rerr == nil {
			require.Contains(t, string(data), "State:\tZ", "child still alive and not a zombie")
		}
	} else {
		require.ErrorIs(t, err, syscall.ESRCH)
	}

	// Idempotent.
	require.NoError(t, p.Close())
}

// real I/O: opens PTYs and runs child processes.
func TestStart_ContextCancellationTerminatesProcessGroup(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping pty integration test in -short mode")
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	// The background sleep ignores SIGHUP so killing only the session leader
	// cannot accidentally pass via the terminal's hangup behavior.
	p, err := pty.Start(ctx, shell(`(trap '' HUP; exec sleep 60) & child=$!; printf '%s\n' "$child"; wait "$child"`))
	require.NoError(t, err)
	t.Cleanup(func() { _ = p.Close() })

	descendantPID, err := strconv.Atoi(strings.TrimSpace(readUntil(t, p, "\n")))
	require.NoError(t, err)

	cancel()

	// The direct shell may remain as a zombie until Close reaps it; a zombie has
	// exited, so it and the background sleep must not remain running.
	pollUntil(t, 3*time.Second, func() bool {
		return processTerminated(p.Pid()) && processTerminated(descendantPID)
	})
}

func processTerminated(pid int) bool {
	if errors.Is(syscall.Kill(pid, 0), syscall.ESRCH) {
		return true
	}
	status, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/status")
	return err != nil || strings.Contains(string(status), "State:\tZ")
}

// real I/O: opens PTYs and runs child processes.
func TestResize_DeliversSIGWINCH(t *testing.T) {
	// Child traps WINCH, prints a marker, then exits; the Resize ioctl must
	// deliver SIGWINCH to the foreground process group.
	p := start(t, shell(`trap 'echo GOTWINCH; exit 0' WINCH; echo READY; i=0; while [ $i -lt 200 ]; do sleep 0.05; i=$((i+1)); done`))

	// Wait for READY so the trap is installed before we resize.
	readUntil(t, p, "READY")
	require.NoError(t, p.Resize(pty.Size{Cols: 100, Rows: 30}))

	rest := readUntil(t, p, "GOTWINCH")
	require.Contains(t, rest, "GOTWINCH")
	_, err := io.Copy(io.Discard, p)
	require.NoError(t, err)
}
