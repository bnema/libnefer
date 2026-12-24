package ssh

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"io"
	"log/slog"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"testing/synctest"
	"time"

	"bnema.dev/libnefer/mux/frame"
	"github.com/stretchr/testify/require"
)

// headerLen is the length of the prefix of a framed message.
const headerLen = 4

// sh runs script with a shell in place of ssh.
func sh(script string) Command { return Command{Path: "sh", Args: []string{"-c", script}} }

func framed(payload []byte) []byte {
	return append(binary.BigEndian.AppendUint32(nil, uint32(len(payload))), payload...)
}

// pipePair returns two connected Conns over in-memory pipes.
func pipePair(t *testing.T) (client, server *Conn) {
	t.Helper()
	clientRead, serverWrite := io.Pipe()
	serverRead, clientWrite := io.Pipe()
	client = NewConn(clientRead, clientWrite, nil)
	server = NewConn(serverRead, serverWrite, nil)
	t.Cleanup(func() { _ = client.Close(); _ = server.Close() })
	return client, server
}

func TestCloseInterruptsBlockedSend(t *testing.T) {
	r, w := io.Pipe()
	c := NewConn(nil, w, nil)

	sent := make(chan error, 1)
	go func() { sent <- c.Send([]byte("blocked")) }()
	// One byte read: the write is in progress and blocked.
	_, err := io.ReadFull(r, make([]byte, 1))
	require.NoError(t, err)
	require.NoError(t, c.Close())
	require.Error(t, <-sent)
}

func TestConnRoundTripRequestAndReply(t *testing.T) {
	client, server := pipePair(t)
	served := make(chan error, 1)
	go func() {
		request, err := server.Recv()
		if err != nil {
			served <- err
			return
		}
		served <- server.Send(append([]byte("re: "), request...))
	}()

	require.NoError(t, client.Send([]byte("hello")))
	reply, err := client.Recv()
	require.NoError(t, err)
	require.Equal(t, []byte("re: hello"), reply)
	require.NoError(t, <-served)
}

// Messages arrive in order, byte for byte, and Send keeps no reference to the
// caller's buffer.
func TestConnRoundTripBinaryMessages(t *testing.T) {
	// cat echoes the framed bytes back.
	c, err := Dial(context.Background(), Command{Path: "cat"}, Options{})
	require.NoError(t, err)
	t.Cleanup(func() { _ = c.Close() })

	messages := [][]byte{{0}, {0, 0xff, 0x1b, '\n'}, bytes.Repeat([]byte{0xa5}, 200<<10), {1, 2, 3}}
	sent := make(chan error, 1)
	go func() {
		for _, message := range messages {
			buf := bytes.Clone(message)
			if err := c.Send(buf); err != nil {
				sent <- err
				return
			}
			clear(buf)
		}
		sent <- nil
	}()
	for i, want := range messages {
		limit := uint64(frame.AbsoluteLimit)
		if i == 2 {
			limit = uint64(len(want))
		}
		got, err := c.RecvBounded(limit)
		require.NoError(t, err)
		require.Equal(t, want, got)
	}
	require.NoError(t, <-sent)
	require.NoError(t, c.Close())
}

func TestConnRejectsZeroLengthMessage(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c := NewConn(bytes.NewReader(make([]byte, headerLen)), io.Discard, nil)
		defer func() { _ = c.Close() }()
		_, err := c.Recv()
		require.ErrorIs(t, err, frame.ErrZeroLength)
	})
}

func TestConnUsesFrameMaximum(t *testing.T) {
	boundary := make([]byte, frame.AbsoluteLimit-1)
	written := &bytes.Buffer{}
	sender := NewConn(nil, written, nil)
	defer func() { _ = sender.Close() }()
	require.NoError(t, sender.Send(boundary))
	require.Equal(t, uint32(len(boundary)), binary.BigEndian.Uint32(written.Bytes()[:headerLen]))

	got, err := NewConn(bytes.NewReader(written.Bytes()), io.Discard, nil).Recv()
	require.NoError(t, err)
	require.True(t, bytes.Equal(boundary, got), "boundary payload was corrupted")

	require.ErrorIs(t, sender.Send(make([]byte, frame.AbsoluteLimit+1)), frame.ErrTooLarge)
	header := binary.BigEndian.AppendUint32(nil, frame.AbsoluteLimit+1)
	_, err = NewConn(bytes.NewReader(header), io.Discard, nil).Recv()
	require.ErrorIs(t, err, frame.ErrTooLarge)
}

func TestRecvBoundedEnforcesCallerLimit(t *testing.T) {
	t.Run("over-limit prefix refused before body", func(t *testing.T) {
		c := NewConn(bytes.NewReader(binary.BigEndian.AppendUint32(nil, 8)), io.Discard, nil)
		_, err := c.RecvBounded(4)
		require.ErrorIs(t, err, frame.ErrTooLarge)
	})
	t.Run("zero limit refuses non-empty frame", func(t *testing.T) {
		c := NewConn(bytes.NewReader(binary.BigEndian.AppendUint32(nil, 1)), io.Discard, nil)
		_, err := c.RecvBounded(0)
		require.ErrorIs(t, err, frame.ErrTooLarge)
	})
	t.Run("in-limit frame round trips", func(t *testing.T) {
		payload := []byte("bounded ssh envelope")
		c := NewConn(bytes.NewReader(framed(payload)), io.Discard, nil)
		got, err := c.RecvBounded(uint64(len(payload)))
		require.NoError(t, err)
		require.Equal(t, payload, got)
	})
}

func TestRecvMapsUnexpectedEOFDuringHeaderToExit(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		exitErr := errors.New("ssh exited with status 255")
		c := newConn(bytes.NewReader([]byte{0}), io.Discard, nil, func() error { return exitErr })
		defer func() { _ = c.Close() }()
		_, err := c.Recv()
		require.ErrorIs(t, err, exitErr)
	})
}

// real I/O: spawns real subprocesses.
func TestRecvReportsExitWhenProcessEndsBeforeOrInsideFrame(t *testing.T) {
	tests := []struct{ name, script string }{
		{name: "before a frame", script: "echo connection refused >&2; exit 255"},
		{name: "inside the header", script: "printf '\\000'; echo connection refused >&2; exit 255"},
		{name: "inside the body", script: "printf '\\000\\000\\000\\010ab'; echo connection refused >&2; exit 255"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var logs bytes.Buffer
			c, err := Dial(context.Background(), sh(tt.script), Options{Logger: slog.New(slog.NewJSONHandler(&logs, nil))})
			require.NoError(t, err)
			t.Cleanup(func() { _ = c.Close() })

			_, err = c.Recv()
			require.ErrorIs(t, err, ErrExit)
			var exit *exec.ExitError
			require.ErrorAs(t, err, &exit)
			require.Equal(t, 255, exit.ExitCode())
			require.NotContains(t, err.Error(), "connection refused")
			require.Contains(t, logs.String(), "connection refused")
		})
	}
}

// real I/O: spawns real subprocesses.
func TestRecvReportsEOFWhenProcessExitsCleanly(t *testing.T) {
	c, err := Dial(context.Background(), sh("exit 0"), Options{})
	require.NoError(t, err)
	_, err = c.Recv()
	require.ErrorIs(t, err, io.EOF)
	require.NotErrorIs(t, err, ErrExit)
	require.NoError(t, c.Close())
}

// real I/O: spawns real subprocesses.
func TestProcessWaiterLogsNonCleanExitStderr(t *testing.T) {
	child := exec.Command("sh", "-c", "echo remote failure >&2; exit 7")
	stdin, err := child.StdinPipe()
	require.NoError(t, err)
	stderr := NewStderr(0)
	child.Stderr = stderr
	require.NoError(t, child.Start())

	var logs bytes.Buffer
	waiter := &processWaiter{cmd: child, stdin: stdin, stderr: stderr, timeout: time.Second, log: slog.New(slog.NewJSONHandler(&logs, nil))}
	require.ErrorIs(t, waiter.close(), ErrExit)
	require.Contains(t, logs.String(), "ssh exited non-cleanly")
	require.Contains(t, logs.String(), "remote failure")
	require.NotContains(t, logs.String(), "exit 7", "log must not include the command line")
}

// real I/O: spawns real subprocesses.
func TestProcessWaiter(t *testing.T) {
	tests := []struct {
		name      string
		cmd       *exec.Cmd
		timeout   time.Duration
		wantBound bool
	}{
		{name: "wedged process is killed after timeout and reaped", cmd: exec.Command("sleep", "30"), timeout: 50 * time.Millisecond, wantBound: true},
		{name: "stderr of a failing command stays out of the error", cmd: exec.Command("sh", "-c", "echo kaboom >&2; exit 7"), timeout: time.Second},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			stdin, err := tt.cmd.StdinPipe()
			require.NoError(t, err)
			stderr := NewStderr(0)
			tt.cmd.Stderr = stderr
			require.NoError(t, tt.cmd.Start())

			started := time.Now()
			err = (&processWaiter{cmd: tt.cmd, stdin: stdin, stderr: stderr, timeout: tt.timeout}).close()
			elapsed := time.Since(started)

			require.ErrorIs(t, err, ErrExit)
			require.NotContains(t, err.Error(), "kaboom")
			if tt.wantBound {
				require.Less(t, elapsed, time.Second)
			}
			require.NotNil(t, tt.cmd.ProcessState, "child must be reaped")
		})
	}
}

// A process left by the command can hold its standard error open: the command
// still ended cleanly.
// real I/O: spawns real subprocesses.
func TestRecvReportsEOFWhenADescendantHoldsStderr(t *testing.T) {
	pidFile := filepath.Join(t.TempDir(), "pid")
	c, err := Dial(context.Background(), sh("sleep 30 >/dev/null & echo $! >"+pidFile), Options{})
	require.NoError(t, err)
	t.Cleanup(func() {
		text, err := os.ReadFile(pidFile)
		require.NoError(t, err)
		pid, err := strconv.Atoi(strings.TrimSpace(string(text)))
		require.NoError(t, err)
		require.NoError(t, syscall.Kill(pid, syscall.SIGKILL))
	})
	_, err = c.Recv()
	require.ErrorIs(t, err, io.EOF)
	require.NotErrorIs(t, err, ErrExit)
	require.NoError(t, c.Close())
}

func TestDialRejectsEmptyCommand(t *testing.T) {
	c, err := Dial(context.Background(), Command{}, Options{})
	require.ErrorIs(t, err, ErrCommand)
	require.Nil(t, c)
}

// real I/O: would spawn a subprocess.
func TestDialCanceledBeforeStart(t *testing.T) {
	marker := filepath.Join(t.TempDir(), "started")
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	c, err := Dial(ctx, sh("touch "+marker+"; sleep 30"), Options{})
	require.ErrorIs(t, err, context.Canceled)
	require.Nil(t, c)
	_, statErr := os.Stat(marker)
	require.ErrorIs(t, statErr, os.ErrNotExist)
}

// The context of Dial does not end a started command.
// real I/O: spawns real subprocesses.
func TestDialContextDoesNotOwnTheProcess(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	c, err := Dial(ctx, Command{Path: "cat"}, Options{})
	require.NoError(t, err)
	t.Cleanup(func() { _ = c.Close() })
	cancel()

	require.NoError(t, c.Send([]byte("still here")))
	got, err := c.Recv()
	require.NoError(t, err)
	require.Equal(t, []byte("still here"), got)
	require.NoError(t, c.Close())
}

// A failing command never leaks its standard error into the error, and the
// logged text is bounded and sanitized.
// real I/O: spawns real subprocesses.
func TestDialBoundedSanitizedStderr(t *testing.T) {
	const marker = "remote-secret-value"
	// A terminal-colored diagnostic, and a long tail the limit must drop.
	script := "printf '\\033[31m" + marker + "\\033[0m' >&2; printf 'A%.0s' $(seq 1 20000) >&2; exit 3"

	var logs bytes.Buffer
	c, err := Dial(context.Background(), sh(script), Options{Logger: slog.New(slog.NewJSONHandler(&logs, nil))})
	require.NoError(t, err)
	t.Cleanup(func() { _ = c.Close() })

	_, err = c.RecvBounded(1 << 10)
	require.ErrorIs(t, err, ErrExit)
	require.NotContains(t, err.Error(), marker)
	require.NotContains(t, err.Error(), "\x1b")
	require.Less(t, len(err.Error()), diagnosticLimit)

	require.Contains(t, logs.String(), "ssh exited non-cleanly")
	require.NotContains(t, logs.String(), `\u001b`)
	require.Less(t, logs.Len(), defaultStderrLimit+2048, "log must stay bounded")
}

// Close ends a child that ignores its stdin, releasing blocked calls.
// real I/O: spawns real subprocesses.
func TestDialCloseTerminatesProcess(t *testing.T) {
	c, err := Dial(context.Background(), sh("exec sleep 30"), Options{})
	require.NoError(t, err)

	received := make(chan error, 1)
	go func() { _, err := c.Recv(); received <- err }()
	sent := make(chan error, 1)
	// Larger than a pipe buffer, so the write cannot finish.
	go func() { sent <- c.Send(make([]byte, 4<<20)) }()

	started := time.Now()
	require.ErrorIs(t, c.Close(), ErrExit, "a killed child is a non-clean exit")
	require.Less(t, time.Since(started), exitTimeout+2*time.Second)
	require.Error(t, <-received)
	require.Error(t, <-sent)
	// A second Close returns the same result.
	require.ErrorIs(t, c.Close(), ErrExit)
}

// One connection can be both streams.
// real I/O: a TCP connection on the loopback interface.
func TestConnCloseSharedStream(t *testing.T) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	defer func() { _ = listener.Close() }()
	conn, err := net.Dial("tcp", listener.Addr().String())
	require.NoError(t, err)
	require.NoError(t, NewConn(conn, conn, nil).Close())
}

func TestConnEOFEndsReceive(t *testing.T) {
	c := NewConn(bytes.NewReader(nil), &bytes.Buffer{}, nil)
	defer func() { _ = c.Close() }()
	_, err := c.Recv()
	require.ErrorIs(t, err, io.EOF)
}

func TestConnReportsACutMessage(t *testing.T) {
	c := NewConn(bytes.NewReader([]byte{0, 0, 0, 2}), io.Discard, nil)
	defer func() { _ = c.Close() }()
	_, err := c.Recv()
	require.Equal(t, io.ErrUnexpectedEOF, err)
}

func TestConnCloseEndsBlockedReceive(t *testing.T) {
	r, w := io.Pipe()
	shutdownErr := errors.New("ssh shutdown failed")
	c := NewConn(r, &bytes.Buffer{}, func() error { return shutdownErr })
	received := make(chan error, 1)
	go func() { _, err := c.Recv(); received <- err }()
	// The write returns once Recv has read it.
	_, err := w.Write([]byte{0})
	require.NoError(t, err)
	require.ErrorIs(t, c.Close(), shutdownErr)
	require.Error(t, <-received)
}

func TestConnCloseDoesNotWaitForUnownedReceive(t *testing.T) {
	r, w := io.Pipe()
	t.Cleanup(func() { _ = w.Close() })
	// The struct hides the Close method of the pipe.
	c := NewConn(struct{ io.Reader }{r}, &bytes.Buffer{}, nil)
	received := make(chan error, 1)
	go func() { _, err := c.Recv(); received <- err }()
	_, err := w.Write([]byte{0})
	require.NoError(t, err)

	closed := make(chan error, 1)
	go func() { closed <- c.Close() }()
	select {
	case err := <-closed:
		require.NoError(t, err)
	case <-time.After(time.Second):
		t.Fatal("Close() waited for an unowned blocked reader")
	}
	select {
	case err := <-received:
		require.Error(t, err)
	case <-time.After(time.Second):
		t.Fatal("Recv() did not finish after Close()")
	}
}
