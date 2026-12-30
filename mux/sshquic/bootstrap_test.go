//go:build unix

package sshquic

import (
	"bufio"
	"bytes"
	"context"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	"bnema.dev/libnefer/mux/quic"
	"github.com/stretchr/testify/require"
	"golang.org/x/sys/unix"
)

const (
	helperArg  = "helper-bootstrap"
	helperWait = 20 * time.Second
)

var helperToken = base64.StdEncoding.EncodeToString(bytes.Repeat([]byte{7}, 32))

func helperReadiness() quic.Readiness {
	return quic.Readiness{
		Version:     1,
		Port:        4242,
		Token:       helperToken,
		Nonce:       base64.StdEncoding.EncodeToString(bytes.Repeat([]byte{9}, 16)),
		Fingerprint: hex.EncodeToString(bytes.Repeat([]byte{1}, 32)),
		ExpiresAt:   time.Now().Add(15 * time.Second).Unix(),
	}
}

// TestHelperBootstrapProcess is not a test: it is the program that the tests
// start as the helper.
func TestHelperBootstrapProcess(t *testing.T) {
	args := flag.Args()
	if len(args) != 3 || args[0] != helperArg {
		return
	}
	mode, dir := args[1], args[2]
	report, err := os.OpenFile(filepath.Join(dir, "report"), os.O_WRONLY, 0)
	if err != nil {
		os.Exit(2)
	}
	null, _ := os.Stat(os.DevNull)
	stdin, _ := os.Stdin.Stat()
	stderr, _ := os.Stderr.Stat()
	_, _ = fmt.Fprintf(report, "%d %t %t\n", os.Getpid(), os.SameFile(null, stdin), os.SameFile(null, stderr))

	switch mode {
	case "ready":
		line, _ := quic.EncodeReadiness(helperReadiness())
		_, _ = fmt.Printf("%s\nsecond line\n", line)
		// Answer one ping, to prove it still runs.
		ping, err := os.Open(filepath.Join(dir, "ping"))
		if err != nil {
			os.Exit(2)
		}
		_, _ = ping.Read(make([]byte, 1))
		_, _ = fmt.Fprintln(report, "pong")
		os.Exit(0)
	case "garbage":
		_, _ = fmt.Printf("{\"token\":%q\n", helperToken)
	case "exit":
		os.Exit(3)
	}
	time.Sleep(time.Minute)
	os.Exit(0)
}

type helperRun struct {
	Helper
	dir    string
	report *bufio.Reader
	file   *os.File
	pid    int
}

func newHelperRun(t *testing.T, mode string) *helperRun {
	t.Helper()
	dir := t.TempDir()
	for _, name := range []string{"report", "ping"} {
		require.NoError(t, unix.Mkfifo(filepath.Join(dir, name), 0o600))
	}
	// Read and write, so that opening does not wait for the helper.
	file, err := os.OpenFile(filepath.Join(dir, "report"), os.O_RDWR, 0)
	require.NoError(t, err)
	t.Cleanup(func() { _ = file.Close() })
	run := &helperRun{
		Helper: Helper{Path: os.Args[0], Args: []string{"-test.run=^TestHelperBootstrapProcess$", "--", helperArg, mode, dir}},
		dir:    dir,
		report: bufio.NewReader(file),
		file:   file,
	}
	// Ends the helper if it was left running, also after a failed assertion.
	t.Cleanup(func() {
		if run.pid == 0 {
			return
		}
		var status unix.WaitStatus
		if pid, err := unix.Wait4(run.pid, &status, unix.WNOHANG, nil); err == nil && pid == 0 {
			_ = unix.Kill(run.pid, unix.SIGKILL)
			_, _ = unix.Wait4(run.pid, &status, 0, nil)
		}
	})
	return run
}

func (r *helperRun) readLine(t *testing.T) string {
	t.Helper()
	require.NoError(t, r.file.SetReadDeadline(time.Now().Add(helperWait)))
	line, err := r.report.ReadString('\n')
	require.NoError(t, err)
	return line
}

// started waits for the helper to run and checks its standard streams.
func (r *helperRun) started(t *testing.T) {
	t.Helper()
	var nullIn, nullErr string
	_, err := fmt.Sscan(r.readLine(t), &r.pid, &nullIn, &nullErr)
	require.NoError(t, err)
	require.Equal(t, strconv.FormatBool(true), nullIn, "stdin is the null device")
	require.Equal(t, strconv.FormatBool(true), nullErr, "stderr is the null device")
}

// requireReaped checks that the helper was killed and waited for.
func (r *helperRun) requireReaped(t *testing.T) {
	t.Helper()
	var status unix.WaitStatus
	_, err := unix.Wait4(r.pid, &status, unix.WNOHANG, nil)
	require.ErrorIs(t, err, unix.ECHILD)
}

func TestSSHServerAddress(t *testing.T) {
	tests := []struct {
		name       string
		connection string
		want       string
	}{
		{name: "IPv4", connection: "203.0.113.5 51000 203.0.113.7 22", want: "203.0.113.7"},
		{name: "IPv6", connection: "2001:db8::5 51000 2001:db8::7 22", want: "2001:db8::7"},
		{name: "loopback", connection: "127.0.0.1 51000 127.0.0.1 22"},
		{name: "empty"},
		{name: "too few fields", connection: "203.0.113.5 51000 203.0.113.7"},
		{name: "too many fields", connection: "203.0.113.5 51000 203.0.113.7 22 extra"},
		{name: "garbage", connection: "not an ssh connection"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			require.Equal(t, test.want, sshServerAddress(test.connection))
		})
	}
}

// real I/O: spawns real subprocesses.
func TestBootstrapForwardsReadinessAndLeavesTheHelperRunning(t *testing.T) {
	run := newHelperRun(t, "ready")
	run.SSHConnection = "203.0.113.5 51000 203.0.113.7 22"
	ctx, cancel := context.WithTimeout(context.Background(), helperWait)
	defer cancel()

	var out bytes.Buffer
	require.NoError(t, Bootstrap(ctx, run.Helper, &out))
	cancel()
	run.started(t)

	require.Equal(t, 1, bytes.Count(out.Bytes(), []byte("\n")))
	require.True(t, bytes.HasSuffix(out.Bytes(), []byte("\n")))
	got, err := quic.ParseReadiness(out.Bytes())
	require.NoError(t, err)
	require.Equal(t, "203.0.113.7", got.SSHAddress)
	require.Equal(t, 4242, got.Port)
	require.Equal(t, helperToken, got.Token)

	session, err := unix.Getsid(run.pid)
	require.NoError(t, err)
	require.Equal(t, run.pid, session, "the helper leads its own session")

	ping, err := os.OpenFile(filepath.Join(run.dir, "ping"), os.O_RDWR, 0)
	require.NoError(t, err)
	defer func() { _ = ping.Close() }()
	_, err = ping.Write([]byte{1})
	require.NoError(t, err)
	require.Equal(t, "pong\n", run.readLine(t), "the helper survives the end of ctx")

	// It then exits, and Bootstrap waits for it: a zombie would still get signals.
	// Nothing else tells when that is done.
	require.Eventually(t, func() bool { return unix.Kill(run.pid, 0) == unix.ESRCH }, helperWait, time.Millisecond)
	run.pid = 0
}

// real I/O: spawns real subprocesses.
func TestBootstrapKillsTheHelperOnError(t *testing.T) {
	gone := errors.New("out is gone")
	closedReader, closedOut := io.Pipe()
	require.NoError(t, closedReader.CloseWithError(gone))

	tests := []struct {
		name, mode string
		out        io.Writer
		want       error
	}{
		{name: "garbage", mode: "garbage", out: io.Discard},
		{name: "early exit", mode: "exit", out: io.Discard},
		{name: "out fails", mode: "ready", out: closedOut, want: gone},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			run := newHelperRun(t, tt.mode)
			ctx, cancel := context.WithTimeout(context.Background(), helperWait)
			defer cancel()

			err := Bootstrap(ctx, run.Helper, tt.out)
			require.Error(t, err)
			require.NoError(t, ctx.Err(), "failed before the deadline")
			if tt.want != nil {
				require.ErrorIs(t, err, tt.want)
			}
			require.NotContains(t, err.Error(), helperToken)
			run.started(t)
			run.requireReaped(t)
		})
	}
}

// real I/O: spawns real subprocesses.
func TestBootstrapKillsASilentHelperWhenContextEnds(t *testing.T) {
	run := newHelperRun(t, "silent")
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	result := make(chan error, 1)
	var out bytes.Buffer
	go func() { result <- Bootstrap(ctx, run.Helper, &out) }()

	run.started(t)
	cancel()
	select {
	case err := <-result:
		require.ErrorIs(t, err, context.Canceled)
	case <-time.After(helperWait):
		t.Fatal("Bootstrap did not return")
	}
	require.Empty(t, out.String())
	run.requireReaped(t)
}

func TestBootstrapRefusesEmptyPath(t *testing.T) {
	require.Error(t, Bootstrap(context.Background(), Helper{}, io.Discard))
}
