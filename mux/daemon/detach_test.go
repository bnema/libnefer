//go:build linux || darwin

package daemon

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"golang.org/x/sys/unix"
)

const (
	helperLockEnv   = "DAEMON_TEST_LOCK"
	helperSocketEnv = "DAEMON_TEST_SOCKET"
)

// report is what a helper process tells the test about itself.
type report struct {
	Role                      string
	PID, ParentPID, SessionID int
	Args                      []string
	Dir                       string
	NullStreams               bool
}

func runHelper(role string) error {
	switch role {
	case "holder":
		owner, err := TryAcquire(os.Getenv(helperLockEnv))
		if err != nil {
			return err
		}
		fmt.Println("locked")
		_, err = io.Copy(io.Discard, os.Stdin)
		return errors.Join(err, owner.Release())
	case "fail":
		fmt.Fprint(os.Stderr, "start-of-output ", strings.Repeat("x", 2*stderrLimit), " cannot bind\n")
		os.Exit(7)
	case "noisy":
		fmt.Fprintln(os.Stderr, "a warning")
		return nil
	case "holder of stderr", "server":
		return converse(role)
	case "leaky launcher", "hung leaky launcher":
		// The child keeps this process's standard error open after it is gone.
		child := exec.Command(os.Args[0])
		child.Env = append(os.Environ(), helperEnv+"=holder of stderr")
		child.Stderr = os.Stderr
		if err := child.Start(); err != nil {
			return err
		}
		if role == "leaky launcher" {
			return nil
		}
		fmt.Fprintln(os.Stderr, "stuck")
		return converse(role)
	case "launcher":
		if err := StartDetached(Command{
			Path: os.Args[0], Args: []string{"serve"},
			Env: append(os.Environ(), helperEnv+"=daemon"),
		}); err != nil {
			return err
		}
		return converse(role)
	case "daemon":
		return converse(role)
	}
	return fmt.Errorf("unknown role %q", role)
}

// converse reports to the test, then answers each line with a new report until
// the test closes the connection.
func converse(role string) error {
	conn, err := net.Dial("unix", os.Getenv(helperSocketEnv))
	if err != nil {
		return err
	}
	defer conn.Close()
	if err := conn.SetDeadline(time.Now().Add(time.Minute)); err != nil {
		return err
	}
	lines := bufio.NewScanner(conn)
	for {
		session, err := unix.Getsid(0)
		if err != nil {
			return err
		}
		dir, err := os.Getwd()
		if err != nil {
			return err
		}
		if err := json.NewEncoder(conn).Encode(report{
			Role: role, PID: os.Getpid(), ParentPID: os.Getppid(), SessionID: session,
			Args: os.Args[1:], Dir: dir, NullStreams: nullStreams(),
		}); err != nil {
			return err
		}
		if !lines.Scan() {
			return lines.Err()
		}
	}
}

func nullStreams() bool {
	null, err := os.Stat(os.DevNull)
	if err != nil {
		return false
	}
	for _, stream := range []*os.File{os.Stdin, os.Stdout, os.Stderr} {
		if info, err := stream.Stat(); err != nil || !os.SameFile(info, null) {
			return false
		}
	}
	return true
}

type peer struct {
	conn net.Conn
	dec  *json.Decoder
}

func (p peer) read(t *testing.T) report {
	t.Helper()
	var r report
	require.NoError(t, p.dec.Decode(&r))
	return r
}

// listen returns the socket the helper processes connect to.
func listen(t *testing.T) *net.UnixListener {
	t.Helper()
	// A short path: that of a Unix socket is limited.
	sockets, err := os.MkdirTemp("", "d")
	require.NoError(t, err)
	t.Cleanup(func() { _ = os.RemoveAll(sockets) })
	listener, err := net.ListenUnix("unix", &net.UnixAddr{Name: filepath.Join(sockets, "s"), Net: "unix"})
	require.NoError(t, err)
	t.Cleanup(func() { _ = listener.Close() })
	require.NoError(t, listener.SetDeadline(time.Now().Add(30*time.Second)))
	return listener
}

// accept waits for count helper processes and indexes them by role.
func accept(t *testing.T, listener *net.UnixListener, count int) (map[string]peer, map[string]report) {
	t.Helper()
	peers := make(map[string]peer)
	reports := make(map[string]report)
	for range count {
		conn, err := listener.Accept()
		require.NoError(t, err)
		t.Cleanup(func() { _ = conn.Close() })
		require.NoError(t, conn.SetDeadline(time.Now().Add(30*time.Second)))
		p := peer{conn: conn, dec: json.NewDecoder(conn)}
		r := p.read(t)
		peers[r.Role], reports[r.Role] = p, r
	}
	return peers, reports
}

// requireAlive asks a helper process for a new report.
func requireAlive(t *testing.T, p peer) report {
	t.Helper()
	_, err := fmt.Fprintln(p.conn, "again")
	require.NoError(t, err)
	return p.read(t)
}

func helperCommand(listener *net.UnixListener, role string) Command {
	return Command{
		Path: os.Args[0],
		Env:  append(os.Environ(), helperEnv+"="+role, helperSocketEnv+"="+listener.Addr().String()),
	}
}

// real I/O: real processes, in two sessions.
func TestRunLauncherAndStartDetached(t *testing.T) {
	listener := listen(t)
	dir := t.TempDir()
	command := helperCommand(listener, "launcher")
	command.Args, command.Dir = []string{"launch"}, dir

	launched := make(chan error, 1)
	go func() { launched <- RunLauncher(t.Context(), command) }()

	peers, reports := accept(t, listener, 2)
	launcher, server := reports["launcher"], reports["daemon"]

	select {
	case err := <-launched:
		t.Fatalf("RunLauncher returned while the launcher ran: %v", err)
	default:
	}
	require.NoError(t, peers["launcher"].conn.Close())
	require.NoError(t, <-launched)

	session, err := unix.Getsid(0)
	require.NoError(t, err)
	require.Equal(t, session, launcher.SessionID)
	require.Equal(t, server.PID, server.SessionID, "the daemon leads its session")
	require.NotEqual(t, session, server.SessionID)
	require.True(t, server.NullStreams)
	require.Equal(t, []string{"serve"}, server.Args)
	require.Equal(t, []string{"launch"}, launcher.Args)
	for _, r := range []report{launcher, server} {
		want, err := os.Stat(dir)
		require.NoError(t, err)
		got, err := os.Stat(r.Dir)
		require.NoError(t, err)
		require.True(t, os.SameFile(want, got), "%s runs in %s", r.Role, r.Dir)
	}

	// The daemon outlives the launcher and is no longer its child.
	require.NotEqual(t, launcher.PID, requireAlive(t, peers["daemon"]).ParentPID)
}

// real I/O: real processes; the context ends while the launcher runs.
func TestRunLauncherContext(t *testing.T) {
	tests := []struct {
		name string
		role string
		// survivor is the process that must outlive the launcher.
		survivor string
		wantErr  string
	}{
		{name: "kills the launcher, not the detached daemon", role: "launcher", survivor: "daemon"},
		{name: "returns while its standard error stays open", role: "hung leaky launcher", survivor: "holder of stderr", wantErr: "stuck"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			listener := listen(t)
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			launched := make(chan error, 1)
			go func() { launched <- RunLauncher(ctx, helperCommand(listener, tt.role)) }()
			peers, reports := accept(t, listener, 2)

			cancel()
			err := <-launched

			require.ErrorIs(t, err, context.Canceled)
			require.ErrorContains(t, err, tt.wantErr)
			var exit *exec.ExitError
			require.ErrorAs(t, err, &exit, "the launcher was killed")
			require.Equal(t, -1, exit.ExitCode())
			require.ErrorIs(t, unix.Kill(reports[tt.role].PID, 0), unix.ESRCH)
			requireAlive(t, peers[tt.survivor])
		})
	}
}

// real I/O: real processes; the context ends before the launcher starts.
func TestRunLauncherEndedContext(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	require.ErrorIs(t, RunLauncher(ctx, Command{Path: os.Args[0]}), context.Canceled)
}

// real I/O: real processes; a child of the launcher keeps its standard error.
func TestRunLauncherSucceedsWhileItsStandardErrorStaysOpen(t *testing.T) {
	listener := listen(t)
	launched := make(chan error, 1)
	go func() { launched <- RunLauncher(t.Context(), helperCommand(listener, "leaky launcher")) }()
	peers, _ := accept(t, listener, 1)

	require.NoError(t, <-launched)
	requireAlive(t, peers["holder of stderr"])
}

// real I/O: real processes.
func TestRunLauncherFailure(t *testing.T) {
	tests := []struct {
		name     string
		command  Command
		wantCode int
		wantErr  string
	}{
		{name: "standard error is kept", command: Command{Path: os.Args[0], Env: append(os.Environ(), helperEnv+"=fail")}, wantCode: 7, wantErr: "cannot bind"},
		{name: "success ignores standard error", command: Command{Path: os.Args[0], Env: append(os.Environ(), helperEnv+"=noisy")}},
		{name: "missing program", command: Command{Path: "/nonexistent/program"}, wantErr: "no such file"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := RunLauncher(t.Context(), tt.command)
			if tt.wantErr == "" {
				require.NoError(t, err)
				return
			}
			require.ErrorContains(t, err, tt.wantErr)
			require.NotContains(t, err.Error(), "start-of-output")
			require.Less(t, len(err.Error()), stderrLimit+100)
			if tt.wantCode != 0 {
				var exit *exec.ExitError
				require.ErrorAs(t, err, &exit)
				require.Equal(t, tt.wantCode, exit.ExitCode())
			}
		})
	}
}

// real I/O: the program does not exist.
func TestStartDetachedReportsAMissingProgram(t *testing.T) {
	require.ErrorIs(t, StartDetached(Command{Path: "/nonexistent/program"}), os.ErrNotExist)
}
