//go:build darwin

package pty_test

import (
	"context"
	"io"
	"strings"
	"testing"
	"time"

	"bnema.dev/libnefer/mux/pty"
	"github.com/stretchr/testify/require"
)

// real I/O: spawns real subprocesses or PTYs.
func TestStart_DarwinEchoAndOutputEOF(t *testing.T) {
	require.Equal(t, "hello", readAll(t, start(t, shell("printf hello"))))

	echo := start(t, pty.Options{Command: "cat", Size: initialSize})
	_, err := io.WriteString(echo, "roundtrip\n")
	require.NoError(t, err)
	require.Contains(t, readUntil(t, echo, "roundtrip"), "roundtrip")
}

// real I/O: spawns real subprocesses or PTYs.
func TestStart_DarwinResizeAndForegroundPgid(t *testing.T) {
	const ready = "__pty_ready__"
	p := start(t, shell("stty -echo; printf '__pty_ready__\\n'; IFS= read -r release; stty size"))

	require.Contains(t, readUntil(t, p, ready+"\r\n"), ready)
	pgid, err := p.ForegroundPgid()
	require.NoError(t, err)
	require.Positive(t, pgid)
	require.NoError(t, p.Resize(pty.Size{Cols: 120, Rows: 40}))
	_, err = io.WriteString(p, "release\n")
	require.NoError(t, err)
	require.Equal(t, "40 120", strings.TrimSpace(readAll(t, p)))
}

// real I/O: opens a PTY and runs a child process.
func TestStart_DarwinContextCancellationEndsStream(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping pty integration test in -short mode")
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	p, err := pty.Start(ctx, shell("exec sleep 60"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = p.Close() })

	streamEnded := make(chan error, 1)
	go func() {
		_, err := io.Copy(io.Discard, p)
		streamEnded <- err
	}()

	cancel()
	select {
	case err := <-streamEnded:
		require.NoError(t, err)
	case <-time.After(5 * time.Second):
		t.Fatal("pty stream did not end after context cancellation")
	}
}
