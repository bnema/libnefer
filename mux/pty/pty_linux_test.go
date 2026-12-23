//go:build linux

package pty_test

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"runtime"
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

	// After Close the child must be gone and reaped: a zombie would still
	// accept signal 0.
	require.ErrorIs(t, syscall.Kill(pid, 0), syscall.ESRCH)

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

// real I/O: leaves a detached process holding the terminal open.
func TestClose_UnblocksReadHeldOpenByDetachedProcess(t *testing.T) {
	if _, err := exec.LookPath("setsid"); err != nil {
		t.Skip("setsid not available")
	}
	p := start(t, shell(`setsid sh -c 'echo "$$ READY"; exec sleep 60' & wait`))
	detached, err := strconv.Atoi(strings.Fields(readUntil(t, p, "READY\r\n"))[0])
	require.NoError(t, err)
	t.Cleanup(func() { _ = syscall.Kill(detached, syscall.SIGKILL) })

	readErr := make(chan error, 1)
	go func() {
		_, err := p.Read(make([]byte, 64))
		readErr <- err
	}()
	stacks := make([]byte, 1<<20)
	pollUntil(t, 3*time.Second, func() bool {
		return strings.Contains(string(stacks[:runtime.Stack(stacks, true)]), "pty.(*PTY).Read(")
	})

	require.NoError(t, p.Close())
	select {
	case err := <-readErr:
		require.ErrorIs(t, err, os.ErrClosed)
	case <-time.After(3 * time.Second):
		t.Fatal("Close did not unblock Read")
	}
	require.NoError(t, syscall.Kill(detached, 0), "the detached process should still be running")
}

// real I/O: writes more than the terminal buffers to a slow reader.
func TestWrite_LargeInputIsComplete(t *testing.T) {
	input := []byte(strings.Repeat("0123456789abcdef", 1<<16))
	p := start(t, shell(fmt.Sprintf("stty raw -echo; echo READY; sleep 0.3; head -c %d | sha256sum", len(input))))
	readUntil(t, p, "READY\n")

	type result struct {
		n   int
		err error
	}
	written := make(chan result, 1)
	go func() {
		n, err := p.Write(input)
		written <- result{n, err}
	}()
	select {
	case res := <-written:
		require.NoError(t, res.err)
		require.Equal(t, len(input), res.n)
	case <-time.After(10 * time.Second):
		t.Fatal("timed out writing to pty")
	}

	require.Contains(t, readAll(t, p), fmt.Sprintf("%x", sha256.Sum256(input)))
}
