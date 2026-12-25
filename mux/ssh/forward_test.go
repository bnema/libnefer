package ssh

import (
	"bufio"
	"context"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"net"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"testing"
	"time"

	"bnema.dev/libnefer/mux/unixsock"
	"github.com/stretchr/testify/require"
)

// held keeps the connections of the helper from being collected.
var held []net.Conn

// helper runs TestForwardHelper in place of ssh.
func helper(mode, local string) Command {
	return Command{Path: os.Args[0], Args: []string{"-test.run=^TestForwardHelper$", "--", mode, local}}
}

// Not a test: the process that the other tests start.
func TestForwardHelper(t *testing.T) {
	args := flag.Args()
	if len(args) != 2 {
		t.Skip("only runs as a child of the tests")
	}
	mode, local := args[0], args[1]
	if mode == "parent" {
		if _, err := Forward(context.Background(), helper("serve", local), local, Options{}); err != nil {
			os.Exit(1)
		}
		fmt.Println("forwarding")
		_, _ = io.Copy(io.Discard, os.Stdin)
		os.Exit(1)
	}
	if mode == "grandchild" {
		signal.Ignore(syscall.SIGTERM)
		conn, err := net.Dial("unix", local)
		if err != nil {
			os.Exit(2)
		}
		_, _ = conn.Read(make([]byte, 1)) // until the test closes it
		os.Exit(0)
	}
	if mode == "stubborn" {
		signal.Ignore(syscall.SIGTERM)
	}
	if mode == "nosocket" {
		// As ssh when it cannot bind and goes on.
		fmt.Fprintln(os.Stderr, "remote-secret: cannot bind")
		fmt.Println(readyMark)
		time.Sleep(time.Minute)
		os.Exit(2)
	}
	if name, spawns := strings.CutPrefix(mode, "spawn-"); spawns {
		mode = name
		child := exec.Command(os.Args[0], helper("grandchild", local+".g").Args...)
		child.Stderr = os.Stderr // as a proxy, it holds the standard error
		if err := child.Start(); err != nil {
			os.Exit(2)
		}
		if mode == "hang" {
			time.Sleep(time.Minute)
			os.Exit(2)
		}
	}
	listener, err := net.Listen("unix", local)
	if err != nil {
		os.Exit(2)
	}
	// Noise of a shell, then the mark in two writes.
	fmt.Print("welcome\n" + readyMark[:5])
	fmt.Println(readyMark[5:])
	for {
		conn, err := listener.Accept()
		if err != nil {
			os.Exit(2)
		}
		held = append(held, conn) // left open until the process ends
		// The check for a stale socket connects too, and writes nothing.
		var order [1]byte
		if _, err := conn.Write([]byte{'+'}); err != nil {
			continue
		}
		if mode == "die" || mode == "quit" {
			if _, err := conn.Read(order[:]); err != nil {
				continue
			}
			if mode == "quit" {
				os.Exit(0)
			}
			fmt.Fprintln(os.Stderr, "remote-secret: Connection timed out")
			os.Exit(255)
		}
	}
}

func socketPath(t *testing.T) string {
	t.Helper()
	// t.TempDir can be too long for a socket.
	dir, err := os.MkdirTemp("", "fwd")
	require.NoError(t, err)
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	return filepath.Join(dir, "s")
}

// connect returns a connection that the helper has accepted.
func connect(t *testing.T, local string) net.Conn {
	t.Helper()
	conn, err := net.Dial("unix", local)
	require.NoError(t, err)
	t.Cleanup(func() { _ = conn.Close() })
	_, err = io.ReadFull(conn, make([]byte, 1))
	require.NoError(t, err)
	return conn
}

func forward(t *testing.T, mode, local string, o Options) *Forwarding {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	f, err := Forward(ctx, helper(mode, local), local, o)
	require.NoError(t, err)
	t.Cleanup(func() { _ = f.Close() })
	return f
}

func TestForwardCommand(t *testing.T) {
	cmd, err := ForwardCommand("-user@host", CommandOptions{ConnectTimeout: 5 * time.Second, Compression: true, BatchMode: true}, "/run/a:b %h/s", `/r\~/s`)
	require.NoError(t, err)
	require.Equal(t, Command{Path: "ssh", Args: []string{
		"-N", "-T",
		"-o", "ConnectTimeout=5",
		"-o", "Compression=yes",
		"-o", "BatchMode=yes",
		"-o", "ExitOnForwardFailure=no",
		"-o", "StreamLocalBindMask=0177",
		"-o", "StreamLocalBindUnlink=no",
		"-o", "ControlMaster=no",
		"-o", "ControlPath=none",
		"-o", "ForkAfterAuthentication=no",
		"-o", "ClearAllForwardings=no",
		"-o", "PermitLocalCommand=yes",
		"-o", "LocalCommand=echo libnefer-forward-ready",
		"-L", `/run/a\:b %%h/s:/r\\~/s`,
		"--", "-user@host",
	}}, cmd)
}

func TestForwardCommandRefusesPaths(t *testing.T) {
	for _, path := range []string{"", "s", "./s", "~/s", "8080", "/a/${HOME}/s", "/a\x00"} {
		_, err := ForwardCommand("host", CommandOptions{}, path, "/r")
		require.ErrorIs(t, err, ErrForwardPath, "local %q", path)
		_, err = ForwardCommand("host", CommandOptions{}, "/l", path)
		require.ErrorIs(t, err, ErrForwardPath, "remote %q", path)
	}
}

func TestForwardCommandPathLength(t *testing.T) {
	path := func(n int) string { return "/" + strings.Repeat("a", n-1) }
	_, err := ForwardCommand("host", CommandOptions{}, path(pathLimit), path(pathLimit))
	require.NoError(t, err)
	_, err = ForwardCommand("host", CommandOptions{}, path(pathLimit+1), "/r")
	require.ErrorIs(t, err, ErrForwardPath)
	_, err = ForwardCommand("host", CommandOptions{}, "/l", path(pathLimit+1))
	require.ErrorIs(t, err, ErrForwardPath)
	_, err = ForwardCommand("host", CommandOptions{}, "/l", path(pathLimit-1)+"%")
	require.ErrorIs(t, err, ErrForwardPath, "ssh counts it twice")
}

// The longest local path can be bound.
// real I/O: uses a Unix socket.
func TestForwardLocalPathLimit(t *testing.T) {
	t.Chdir(filepath.Dir(socketPath(t)))
	// The limit is on the address, which can be relative.
	listener, err := net.Listen("unix", strings.Repeat("a", pathLimit))
	require.NoError(t, err)
	require.NoError(t, listener.Close())
}

// ssh reads back the paths it was given.
// real I/O: spawns ssh, which does not connect with -G.
func TestForwardCommandPathsSurviveSSH(t *testing.T) {
	if _, err := exec.LookPath("ssh"); err != nil {
		t.Skip("ssh is not installed")
	}
	local, remote := `/l a:b/%h/~/\:x/$HOME/[1]"'#`, `/r:%%\`
	cmd, err := ForwardCommand("host", CommandOptions{}, local, remote)
	require.NoError(t, err)
	out, err := exec.Command(cmd.Path, append([]string{"-G", "-F", "/dev/null"}, cmd.Args...)...).Output()
	require.NoError(t, err)
	require.Contains(t, string(out), "\nlocalforward "+local+" "+remote+"\n")
}

// real I/O: spawns real subprocesses and uses Unix sockets.
func TestForwardAndClose(t *testing.T) {
	local := socketPath(t)
	f := forward(t, "serve", local, Options{})
	connect(t, local)
	require.NoError(t, f.Err())

	pgid, err := syscall.Getpgid(f.waiter.cmd.Process.Pid)
	require.NoError(t, err)
	require.NotEqual(t, syscall.Getpgrp(), pgid, "terminal signals must not reach ssh")

	require.NoError(t, f.Close())
	<-f.Done()
	require.NoError(t, f.Err())
	require.NotNil(t, f.waiter.cmd.ProcessState, "child must be reaped")
	require.NoFileExists(t, local)
	require.NoError(t, f.Close())
}

// real I/O: spawns real subprocesses and uses Unix sockets.
func TestForwardCloseKillsStubbornProcess(t *testing.T) {
	local := socketPath(t)
	f := forward(t, "stubborn", local, Options{})
	started := time.Now()
	require.NoError(t, f.Close())
	require.Less(t, time.Since(started), exitTimeout+2*time.Second)
	require.NoFileExists(t, local)
}

// real I/O: spawns real subprocesses and uses Unix sockets.
func TestForwardReportsDeath(t *testing.T) {
	tests := []struct {
		mode    string
		failure Failure
	}{
		{mode: "die", failure: FailureTimeout},
		{mode: "quit", failure: FailureNone},
	}
	for _, tt := range tests {
		t.Run(tt.mode, func(t *testing.T) {
			local := socketPath(t)
			var logs strings.Builder
			f := forward(t, tt.mode, local, Options{Logger: slog.New(slog.NewTextHandler(&logs, nil))})
			_, err := connect(t, local).Write([]byte{'!'})
			require.NoError(t, err)
			<-f.Done()

			require.ErrorIs(t, f.Err(), ErrExit)
			require.NotContains(t, f.Err().Error(), "remote-secret")
			var failure *ForwardError
			require.ErrorAs(t, f.Err(), &failure)
			require.Equal(t, tt.failure, failure.Failure)
			require.Contains(t, logs.String(), "ssh forwarding ended")
			require.NoFileExists(t, local)
			require.Equal(t, f.Err(), f.Close())
		})
	}
}

// real I/O: spawns real subprocesses.
func TestForwardReportsStartFailure(t *testing.T) {
	f, err := Forward(context.Background(), sh("echo 'u@h: Permission denied (publickey).' >&2; exit 255"), socketPath(t), Options{})
	require.Nil(t, f)
	require.ErrorIs(t, err, ErrExit)
	var exit *exec.ExitError
	require.ErrorAs(t, err, &exit)
	require.NotContains(t, err.Error(), "publickey")
	var failure *ForwardError
	require.ErrorAs(t, err, &failure)
	require.Equal(t, FailureAuthentication, failure.Failure)
	require.Contains(t, failure.Stderr, "publickey")
}

// real I/O: spawns real subprocesses and uses Unix sockets.
func TestForwardLocalPathAlreadyThere(t *testing.T) {
	t.Run("stale socket is replaced", func(t *testing.T) {
		local := socketPath(t)
		listener, err := net.ListenUnix("unix", &net.UnixAddr{Name: local, Net: "unix"})
		require.NoError(t, err)
		listener.SetUnlinkOnClose(false)
		require.NoError(t, listener.Close())
		forward(t, "serve", local, Options{})
		connect(t, local)
	})
	t.Run("socket in use is kept", func(t *testing.T) {
		local := socketPath(t)
		listener, err := net.Listen("unix", local)
		require.NoError(t, err)
		defer func() { _ = listener.Close() }()
		_, err = Forward(context.Background(), helper("serve", local), local, Options{})
		require.ErrorIs(t, err, unixsock.ErrInUse)
		require.FileExists(t, local)
	})
	t.Run("other file is kept", func(t *testing.T) {
		local := socketPath(t)
		require.NoError(t, os.WriteFile(local, nil, 0o600))
		_, err := Forward(context.Background(), helper("serve", local), local, Options{})
		require.ErrorIs(t, err, unixsock.ErrForeignPath)
		require.FileExists(t, local)
	})
	t.Run("close keeps a socket taken over", func(t *testing.T) {
		local := socketPath(t)
		f := forward(t, "serve", local, Options{})
		require.NoError(t, os.Remove(local))
		listener, err := net.Listen("unix", local)
		require.NoError(t, err)
		defer func() { _ = listener.Close() }()
		require.NoError(t, f.Close())
		require.FileExists(t, local)
	})
}

// real I/O: spawns real subprocesses.
func TestForwardStartRefused(t *testing.T) {
	_, err := Forward(context.Background(), Command{}, "/s", Options{})
	require.ErrorIs(t, err, ErrCommand)

	local := socketPath(t)
	for range 2 { // the path is free again after a failure
		_, err = Forward(context.Background(), Command{Path: "/nonexistent/ssh"}, local, Options{})
		require.ErrorIs(t, err, os.ErrNotExist)
	}

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err = Forward(ctx, sh("exit 0"), socketPath(t), Options{})
	require.ErrorIs(t, err, context.Canceled)
}

// The context ends a start that never gets ready.
// real I/O: spawns real subprocesses.
func TestForwardContextEndsStart(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	f, err := Forward(ctx, sh("echo not ready; exec sleep 30"), socketPath(t), Options{})
	require.Nil(t, f)
	require.ErrorIs(t, err, context.DeadlineExceeded)
}

// real I/O: spawns real subprocesses and uses Unix sockets.
func TestForwardEndsWithItsParent(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("Pdeathsig is Linux only")
	}
	local := socketPath(t)
	parent := exec.Command(os.Args[0], helper("parent", local).Args...)
	stdin, err := parent.StdinPipe()
	require.NoError(t, err)
	t.Cleanup(func() { _ = stdin.Close() })
	stdout, err := parent.StdoutPipe()
	require.NoError(t, err)
	require.NoError(t, parent.Start())
	line, err := bufio.NewReader(stdout).ReadString('\n')
	require.NoError(t, err)
	require.Equal(t, "forwarding\n", line)

	conn := connect(t, local)
	require.NoError(t, parent.Process.Kill())
	_ = parent.Wait()
	// The child holds the connection until it dies.
	require.NoError(t, conn.SetReadDeadline(time.Now().Add(10*time.Second)))
	_, err = conn.Read(make([]byte, 1))
	require.ErrorIs(t, err, io.EOF)
}

// ssh binds late: a second start must not take the socket of the first one, or
// believe that it is its own.
// real I/O: spawns real subprocesses and uses Unix sockets.
func TestForwardOneAtATime(t *testing.T) {
	local := socketPath(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	listener, err := net.ListenUnix("unix", &net.UnixAddr{Name: local + ".g", Net: "unix"})
	require.NoError(t, err)
	defer func() { _ = listener.Close() }()
	require.NoError(t, listener.SetDeadline(time.Now().Add(30*time.Second)))
	ended := make(chan error, 1)
	go func() {
		_, err := Forward(ctx, helper("spawn-hang", local), local, Options{})
		ended <- err
	}()
	grandchild, err := listener.Accept() // the first one runs, without a socket
	require.NoError(t, err)
	defer func() { _ = grandchild.Close() }()

	_, err = Forward(context.Background(), helper("serve", local), local, Options{})
	require.ErrorIs(t, err, unixsock.ErrInUse)

	cancel()
	require.ErrorIs(t, <-ended, context.Canceled)
	require.NoError(t, forward(t, "serve", local, Options{}).Close())
	forward(t, "serve", local, Options{}) // free again after Close
}

// A command that says it is ready without the local socket is ended.
// real I/O: spawns real subprocesses.
func TestForwardWithoutLocalSocket(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	local := socketPath(t)
	f, err := Forward(ctx, helper("nosocket", local), local, Options{})
	require.Nil(t, f)
	require.ErrorIs(t, err, ErrExit)
	require.NotContains(t, err.Error(), "remote-secret")
	var failure *ForwardError
	require.ErrorAs(t, err, &failure)
	require.Contains(t, failure.Stderr, "cannot bind")
}

// The processes that ssh started end with it, even when they ignore SIGTERM.
// real I/O: spawns real subprocesses and uses Unix sockets.
func TestForwardEndsTheProcessesOfSSH(t *testing.T) {
	for _, mode := range []string{"close", "death", "cancel"} {
		t.Run(mode, func(t *testing.T) {
			local := socketPath(t)
			listener, err := net.ListenUnix("unix", &net.UnixAddr{Name: local + ".g", Net: "unix"})
			require.NoError(t, err)
			defer func() { _ = listener.Close() }()
			require.NoError(t, listener.SetDeadline(time.Now().Add(30*time.Second)))
			var grandchild net.Conn
			accept := func() {
				grandchild, err = listener.Accept()
				require.NoError(t, err)
				t.Cleanup(func() { _ = grandchild.Close() })
			}

			switch mode {
			case "close":
				f := forward(t, "spawn-serve", local, Options{})
				accept()
				require.NoError(t, f.Close())
			case "death":
				f := forward(t, "spawn-die", local, Options{})
				accept()
				_, err := connect(t, local).Write([]byte{'!'})
				require.NoError(t, err)
				<-f.Done()
			case "cancel":
				ctx, cancel := context.WithCancel(context.Background())
				defer cancel()
				failed := make(chan error, 1)
				go func() {
					_, err := Forward(ctx, helper("spawn-hang", local), local, Options{})
					failed <- err
				}()
				accept()
				cancel()
				require.ErrorIs(t, <-failed, context.Canceled)
			}

			// The grandchild holds the connection until it dies.
			require.NoError(t, grandchild.SetReadDeadline(time.Now().Add(10*time.Second)))
			_, err = grandchild.Read(make([]byte, 1))
			require.ErrorIs(t, err, io.EOF)
		})
	}
}
