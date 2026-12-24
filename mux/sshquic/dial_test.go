package sshquic

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"errors"
	"fmt"
	"math/big"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
	"unicode"

	quicgo "github.com/quic-go/quic-go"
	"github.com/stretchr/testify/require"

	"bnema.dev/libnefer/mux/quic"
	"bnema.dev/libnefer/mux/ssh"
)

var dialTestConfig = quic.Config{Protocol: "test/1", ServerName: "test-server"}

// dialHelper is a shell script that runs in place of ssh. The script has the
// function ready, which prints the readiness line, and started, which publishes
// the process ID given to it.
type dialHelper struct {
	command ssh.Command
	pidFile string
}

func newDialHelper(t *testing.T, line, script string) dialHelper {
	t.Helper()
	pidFile := filepath.Join(t.TempDir(), "pid")
	const functions = `
pidfile=$1 line=$2
ready() { printf '%s\n' "$line"; }
started() { echo "$1" >"$pidfile.new" && mv "$pidfile.new" "$pidfile"; }
`
	return dialHelper{
		command: ssh.Command{Path: "sh", Args: []string{"-c", functions + script, "sh", pidFile, line}},
		pidFile: pidFile,
	}
}

// pid waits for the process ID that the script publishes. A new file gives no
// notification, so this polls.
func (h dialHelper) pid(t *testing.T) int {
	t.Helper()
	guard := time.After(10 * time.Second)
	ticker := time.NewTicker(5 * time.Millisecond)
	defer ticker.Stop()
	for {
		if raw, err := os.ReadFile(h.pidFile); err == nil {
			pid, err := strconv.Atoi(strings.TrimSpace(string(raw)))
			require.NoError(t, err)
			return pid
		}
		select {
		case <-guard:
			t.Fatal("the helper did not start")
		case <-ticker.C:
		}
	}
}

// requireGone checks that the helper has ended and was waited for: a zombie
// would still accept a signal.
func (h dialHelper) requireGone(t *testing.T) {
	t.Helper()
	require.ErrorIs(t, syscall.Kill(h.pid(t), 0), syscall.ESRCH, "the helper must not outlive Dial")
}

func dialTestServer(t *testing.T) (*quic.Server, quic.Readiness) {
	t.Helper()
	server, readiness, err := quic.NewServer(dialTestConfig)
	require.NoError(t, err)
	t.Cleanup(func() { _ = server.Close() })
	return server, readiness
}

func dialTestLine(t *testing.T, readiness quic.Readiness) string {
	t.Helper()
	line, err := quic.EncodeReadiness(readiness)
	require.NoError(t, err)
	return string(line)
}

// requireDialError checks the step that failed, and that the error text has no
// secret.
func requireDialError(t *testing.T, err error, stage Stage, action string, readiness quic.Readiness) *Error {
	t.Helper()
	var dialErr *Error
	require.ErrorAs(t, err, &dialErr)
	require.Equal(t, stage, dialErr.Stage)
	require.Equal(t, action, dialErr.Action)
	require.NotErrorIs(t, err, ssh.ErrExit)
	message := err.Error()
	require.Contains(t, message, action)
	for _, secret := range []string{readiness.Token, readiness.Nonce, readiness.Fingerprint} {
		if secret != "" {
			require.NotContains(t, message, secret)
		}
	}
	require.NotContains(t, message, "token")
	require.NotContains(t, message, "nonce")
	return dialErr
}

// requireDialRoundTrip dials server through the helper and exchanges messages.
func requireDialRoundTrip(t *testing.T, server *quic.Server, helper dialHelper) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 14*time.Second)
	defer cancel()
	type result struct {
		conn *quic.Conn
		err  error
	}
	accepted := make(chan result, 1)
	go func() {
		conn, err := server.Accept(ctx)
		accepted <- result{conn, err}
	}()
	// The readiness has no address, so the host of the ssh target is dialed.
	dialCtx, endDial := context.WithCancel(ctx)
	defer endDial()
	client, err := Dial(dialCtx, Options{Command: helper.command, Host: "user@127.0.0.1:22", QUIC: dialTestConfig})
	require.NoError(t, err)
	defer func() { _ = client.Close() }()
	peer := <-accepted
	require.NoError(t, peer.err)
	defer func() { _ = peer.conn.Close() }()

	endDial() // the connection must not depend on it
	require.NoError(t, client.Send([]byte("ping")))
	got, err := peer.conn.Recv()
	require.NoError(t, err)
	require.Equal(t, "ping", string(got))
	require.NoError(t, peer.conn.Send([]byte("pong")))
	got, err = client.Recv()
	require.NoError(t, err)
	require.Equal(t, "pong", string(got))
}

func TestPeerAddr(t *testing.T) {
	tests := []struct {
		target  string
		port    int
		want    string
		wantErr bool
	}{
		{target: "user@host", port: 2222, want: "host:2222"},
		{target: "user@host:22", port: 2222, want: "host:2222"},
		{target: "host", port: 1, want: "host:1"},
		{target: "user@[::1]", port: 7, want: "[::1]:7"},
		{target: "user@fe80::1%lo", port: 7, want: "[fe80::1%lo]:7"},
		{target: "a@b@host", port: 7, want: "host:7"},
		{target: "ssh://user@host:2200", port: 7, want: "host:7"},
		{target: "ssh://user@host", port: 7, want: "host:7"},
		{target: "ssh://host/", port: 7, want: "host:7"},
		{target: "ssh://user@[::1]:22", port: 7, want: "[::1]:7"},
		{target: "ssh://", port: 7, wantErr: true},
		{target: "host", port: 0, wantErr: true},
		{target: "host", port: 65536, wantErr: true},
		{target: "user@", port: 7, wantErr: true},
	}
	for _, tt := range tests {
		got, err := peerAddr(tt.target, tt.port)
		if tt.wantErr {
			require.Error(t, err)
			continue
		}
		require.NoError(t, err)
		require.Equal(t, tt.want, got)
	}
}

// The helper still works after its readiness line, as when it detaches the
// server: it must not be killed.
// real I/O: a real process and real QUIC UDP sockets.
func TestDialRoundTrip(t *testing.T) {
	server, readiness := dialTestServer(t)
	helper := newDialHelper(t, dialTestLine(t, readiness), `ready; sleep 0.2; started $$`)
	requireDialRoundTrip(t, server, helper)
	_, err := os.Stat(helper.pidFile)
	require.NoError(t, err, "the helper must finish its work before Dial returns")
	helper.requireGone(t)
}

// The remote server can inherit the standard error of the helper. It then
// delays Dial by outputDelay at most, and is left running.
// real I/O: real processes and real QUIC UDP sockets.
func TestDialGrandchildHoldsStderr(t *testing.T) {
	const script = `sleep 60 & started $!; `

	t.Run("after readiness", func(t *testing.T) {
		server, readiness := dialTestServer(t)
		helper := newDialHelper(t, dialTestLine(t, readiness), script+`ready`)
		requireDialRoundTrip(t, server, helper)
		grandchild := helper.pid(t)
		require.NoError(t, syscall.Kill(grandchild, 0), "the server must survive the helper")
		require.NoError(t, syscall.Kill(grandchild, syscall.SIGKILL))
	})

	t.Run("without readiness", func(t *testing.T) {
		helper := newDialHelper(t, "", script+`echo no server >&2`)
		start := time.Now()
		_, err := Dial(context.Background(), Options{Command: helper.command, Host: "127.0.0.1", QUIC: dialTestConfig, ReadyTimeout: 250 * time.Millisecond})
		require.Less(t, time.Since(start), 10*time.Second)
		require.NoError(t, syscall.Kill(helper.pid(t), syscall.SIGKILL))
		dialErr := requireDialError(t, err, StageBootstrap, "read bootstrap readiness", quic.Readiness{})
		require.Equal(t, "no server", dialErr.Stderr)
	})
}

// With no deadline from the caller, ReadyTimeout ends a helper that stalls.
func TestDialStalledHelperUsesReadyTimeout(t *testing.T) {
	helper := newDialHelper(t, "", `started $$; exec sleep 60`)
	start := time.Now()
	_, err := Dial(context.Background(), Options{Command: helper.command, Host: "127.0.0.1", QUIC: dialTestConfig, ReadyTimeout: 250 * time.Millisecond})
	elapsed := time.Since(start)
	requireDialError(t, err, StageBootstrap, "read bootstrap readiness", quic.Readiness{})
	require.ErrorIs(t, err, context.DeadlineExceeded)
	require.GreaterOrEqual(t, elapsed, 200*time.Millisecond, "the timeout must not end early")
	require.Less(t, elapsed, 5*time.Second, "the timeout must end a stalled helper")
	helper.requireGone(t)
}

// The helper is killed while it floods its standard error. With -race, this
// fails if the captured text is read without synchronization.
func TestDialFloodedStderrIsBoundedAndSanitized(t *testing.T) {
	helper := newDialHelper(t, "", `
flood() { printf 'flood-%s\033[31mred\033[0m\001\002-noise\n' "$i" >&2; i=$((i+1)); }
i=0
while [ $i -lt 1000 ]; do flood; done
started $$
while true; do flood; done
`)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() {
		_, err := Dial(ctx, Options{Command: helper.command, Host: "127.0.0.1", QUIC: dialTestConfig})
		done <- err
	}()
	helper.pid(t)
	cancel()
	err := <-done
	dialErr := requireDialError(t, err, StageBootstrap, "read bootstrap readiness", quic.Readiness{})
	require.NotContains(t, err.Error(), "flood", "standard error must never reach the error text")
	require.Contains(t, dialErr.Stderr, "red-noise")
	require.LessOrEqual(t, len(dialErr.Stderr), 512)
	for _, r := range dialErr.Stderr {
		require.False(t, unicode.IsControl(r) && r != '\t' && r != '\n', "control character %q", r)
	}
	helper.requireGone(t)
}

func TestDialHelperFailsWithoutReadiness(t *testing.T) {
	for name, output := range map[string]string{"no output": "", "wrong output": "ready;"} {
		t.Run(name, func(t *testing.T) {
			helper := newDialHelper(t, "not readiness", `started $$; echo 'u@h: Permission denied (publickey).' >&2;`+output+`exit 255`)
			_, err := Dial(context.Background(), Options{Command: helper.command, Host: "127.0.0.1", QUIC: dialTestConfig})
			dialErr := requireDialError(t, err, StageBootstrap, "read bootstrap readiness", quic.Readiness{})
			require.Equal(t, "u@h: Permission denied (publickey).", dialErr.Stderr)
			require.Equal(t, ssh.FailureAuthentication, dialErr.Failure)
			require.NotContains(t, err.Error(), "Permission")
			helper.requireGone(t)
		})
	}
}

// The cause is found even when the text that follows pushes it out of Stderr.
func TestDialClassifiesMoreThanStderr(t *testing.T) {
	_, readiness := dialTestServer(t)
	for action, script := range map[string]string{
		"read bootstrap readiness": "exit 255",
		"reap bootstrap":           "ready; exit 255",
	} {
		helper := newDialHelper(t, dialTestLine(t, readiness), `
echo 'Host key verification failed.' >&2
i=0; while [ $i -lt 100 ]; do echo "noise line $i" >&2; i=$((i+1)); done
`+script)
		_, err := Dial(context.Background(), Options{Command: helper.command, Host: "127.0.0.1", QUIC: dialTestConfig})
		dialErr := requireDialError(t, err, StageBootstrap, action, readiness)
		require.NotContains(t, dialErr.Stderr, "Host key")
		require.Equal(t, ssh.FailureTrust, dialErr.Failure)
	}
}

func TestDialHelperFailsAfterReadiness(t *testing.T) {
	_, readiness := dialTestServer(t)
	helper := newDialHelper(t, dialTestLine(t, readiness), `started $$; ready; echo remote text >&2; exit 73`)
	_, err := Dial(context.Background(), Options{Command: helper.command, Host: "127.0.0.1", QUIC: dialTestConfig})
	dialErr := requireDialError(t, err, StageBootstrap, "reap bootstrap", readiness)
	require.Equal(t, "remote text", dialErr.Stderr)
	require.NotContains(t, err.Error(), "remote text")
	var exitErr *exec.ExitError
	require.ErrorAs(t, err, &exitErr)
	require.Equal(t, 73, exitErr.ExitCode())
	helper.requireGone(t)
}

// real I/O: real processes.
func TestBootstrapBoundsTheExit(t *testing.T) {
	_, readiness := dialTestServer(t)
	line := dialTestLine(t, readiness)
	o := Options{Host: "127.0.0.1", QUIC: dialTestConfig}

	t.Run("a command that stays is killed", func(t *testing.T) {
		helper := newDialHelper(t, line, `ready; started $$; exec sleep 60`)
		o.Command = helper.command
		start := time.Now()
		_, err := bootstrap(context.Background(), o, 200*time.Millisecond)
		require.Less(t, time.Since(start), 10*time.Second)
		requireDialError(t, err, StageBootstrap, "reap bootstrap", readiness)
		require.ErrorIs(t, err, context.DeadlineExceeded)
		helper.requireGone(t)
	})

	// The limit ends here while the standard error is still held.
	t.Run("a command that exits is not", func(t *testing.T) {
		helper := newDialHelper(t, line, `sleep 60 & started $!; ready`)
		o.Command = helper.command
		got, err := bootstrap(context.Background(), o, outputDelay/2)
		require.NoError(t, syscall.Kill(helper.pid(t), syscall.SIGKILL))
		require.NoError(t, err)
		require.Equal(t, readiness.Port, got.Port)
	})

	t.Run("a command that fails in time keeps its exit code", func(t *testing.T) {
		helper := newDialHelper(t, line, `sleep 60 & started $!; ready; exit 73`)
		o.Command = helper.command
		_, err := bootstrap(context.Background(), o, outputDelay/2)
		require.NoError(t, syscall.Kill(helper.pid(t), syscall.SIGKILL))
		var exitErr *exec.ExitError
		require.ErrorAs(t, err, &exitErr)
		require.Equal(t, 73, exitErr.ExitCode())
		require.NotErrorIs(t, err, context.DeadlineExceeded)
	})
}

func TestDialRejectsExpiredReadiness(t *testing.T) {
	readiness := quic.Readiness{
		Version:     1,
		Port:        2222,
		Token:       base64.StdEncoding.EncodeToString([]byte(strings.Repeat("A", 32))),
		Nonce:       base64.StdEncoding.EncodeToString([]byte(strings.Repeat("B", 16))),
		Fingerprint: strings.Repeat("00", 32),
		ExpiresAt:   time.Now().Add(-time.Hour).Unix(),
	}
	helper := newDialHelper(t, dialTestLine(t, readiness), `started $$; ready`)
	_, err := Dial(context.Background(), Options{Command: helper.command, Host: "127.0.0.1", QUIC: dialTestConfig})
	requireDialError(t, err, StageBootstrap, "read bootstrap readiness", readiness)
	require.ErrorContains(t, err, "expired")
	helper.requireGone(t)
}

// Cancellation ends the helper at once, whether Dial waits for its readiness or
// for its exit.
func TestDialCancellationEndsHelper(t *testing.T) {
	_, readiness := dialTestServer(t)
	for name, script := range map[string]string{
		"before readiness": `started $$; exec sleep 60`,
		"after readiness":  `ready; started $$; exec sleep 60`,
	} {
		t.Run(name, func(t *testing.T) {
			helper := newDialHelper(t, dialTestLine(t, readiness), script)
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			done := make(chan error, 1)
			go func() {
				_, err := Dial(ctx, Options{Command: helper.command, Host: "127.0.0.1", QUIC: dialTestConfig})
				done <- err
			}()
			helper.pid(t)
			start := time.Now()
			cancel()
			err := <-done
			require.Less(t, time.Since(start), 3*time.Second, "cancellation must return promptly")
			require.ErrorIs(t, err, context.Canceled)
			var dialErr *Error
			require.ErrorAs(t, err, &dialErr)
			require.Equal(t, StageBootstrap, dialErr.Stage)
			require.NotContains(t, err.Error(), readiness.Token)
			helper.requireGone(t)
		})
	}
}

// The caller's deadline wins over a longer ReadyTimeout.
func TestDialEarlierDeadlineWins(t *testing.T) {
	helper := newDialHelper(t, "", `started $$; exec sleep 60`)
	ctx, cancel := context.WithTimeout(context.Background(), 500*time.Millisecond)
	defer cancel()
	start := time.Now()
	_, err := Dial(ctx, Options{Command: helper.command, Host: "127.0.0.1", QUIC: dialTestConfig, ReadyTimeout: time.Minute})
	require.Less(t, time.Since(start), 5*time.Second)
	requireDialError(t, err, StageBootstrap, "read bootstrap readiness", quic.Readiness{})
	require.ErrorIs(t, err, context.DeadlineExceeded)
	helper.requireGone(t)
}

// real I/O: a real process and real QUIC UDP sockets.
func TestDialReportsQUICFailure(t *testing.T) {
	_, readiness := dialTestServer(t)
	// The wrong fingerprint fails the handshake before the credentials are sent.
	readiness.Fingerprint = strings.Repeat("00", 32)
	helper := newDialHelper(t, dialTestLine(t, readiness), `started $$; echo warning >&2; ready`)
	_, err := Dial(context.Background(), Options{Command: helper.command, Host: "127.0.0.1", QUIC: dialTestConfig})
	dialErr := requireDialError(t, err, StageDial, "dial bootstrap QUIC", readiness)
	require.Empty(t, dialErr.Stderr)
	var quicErr *quic.DialError
	require.ErrorAs(t, err, &quicErr)
	require.Equal(t, []string{net.JoinHostPort("127.0.0.1", strconv.Itoa(readiness.Port))}, quicErr.Addresses())
	helper.requireGone(t)
}

// real I/O: a real process and real QUIC UDP sockets.
func TestDialErrorHasNoPeerText(t *testing.T) {
	public, private, err := ed25519.GenerateKey(nil)
	require.NoError(t, err)
	template := &x509.Certificate{SerialNumber: big.NewInt(1)}
	der, err := x509.CreateCertificate(rand.Reader, template, template, public, private)
	require.NoError(t, err)
	ln, err := quicgo.ListenAddr("127.0.0.1:0", &tls.Config{
		Certificates: []tls.Certificate{{Certificate: [][]byte{der}, PrivateKey: private}},
		NextProtos:   []string{dialTestConfig.Protocol},
	}, &quicgo.Config{MaxIncomingStreams: -1})
	require.NoError(t, err)
	defer func() { _ = ln.Close() }()
	go func() {
		if conn, err := ln.Accept(context.Background()); err == nil {
			_ = conn.CloseWithError(42, "\x1b[31mpeer text")
		}
	}()

	_, readiness := dialTestServer(t)
	readiness.Port = ln.Addr().(*net.UDPAddr).Port
	readiness.Fingerprint = fmt.Sprintf("%x", sha256.Sum256(der))
	helper := newDialHelper(t, dialTestLine(t, readiness), `ready`)
	_, err = Dial(context.Background(), Options{Command: helper.command, Host: "127.0.0.1", QUIC: dialTestConfig})
	requireDialError(t, err, StageDial, "dial bootstrap QUIC", readiness)
	require.NotContains(t, err.Error(), "peer text")
	var appErr *quicgo.ApplicationError
	require.ErrorAs(t, err, &appErr)
	require.EqualValues(t, 42, appErr.ErrorCode)
	require.Empty(t, appErr.ErrorMessage)
}

func TestDialRefusesHostWithoutName(t *testing.T) {
	_, readiness := dialTestServer(t)
	helper := newDialHelper(t, dialTestLine(t, readiness), `ready`)
	_, err := Dial(context.Background(), Options{Command: helper.command, Host: "user@", QUIC: dialTestConfig})
	requireDialError(t, err, StageDial, "resolve QUIC peer", readiness)
}

func TestDialReportsStartFailure(t *testing.T) {
	missing := ssh.Command{Path: filepath.Join(t.TempDir(), "missing")}
	_, err := Dial(context.Background(), Options{Command: missing, Host: "127.0.0.1", QUIC: dialTestConfig})
	requireDialError(t, err, StageBootstrap, "start bootstrap", quic.Readiness{})
	require.ErrorIs(t, err, os.ErrNotExist)
}

func TestDialEndedContextStartsNothing(t *testing.T) {
	expired, cancelExpired := context.WithDeadline(context.Background(), time.Unix(0, 0))
	defer cancelExpired()
	cancelled, cancel := context.WithCancelCause(context.Background())
	cancel(errors.New("probe ended"))
	for _, ctx := range []context.Context{expired, cancelled} {
		helper := newDialHelper(t, "", `started $$`)
		_, err := Dial(ctx, Options{Command: helper.command, Host: "127.0.0.1", QUIC: dialTestConfig})
		requireDialError(t, err, StageBootstrap, "start bootstrap", quic.Readiness{})
		require.ErrorIs(t, err, ctx.Err())
		require.NoFileExists(t, helper.pidFile)
	}
}

func TestDialRefusesInvalidOptions(t *testing.T) {
	helper := newDialHelper(t, "", `started $$`)
	_, err := Dial(context.Background(), Options{Host: "127.0.0.1", QUIC: dialTestConfig})
	require.ErrorIs(t, err, ssh.ErrCommand)
	for _, o := range []Options{
		{Command: helper.command},
		{Command: helper.command, Host: "127.0.0.1", QUIC: dialTestConfig, ReadyTimeout: -1},
		{Command: helper.command, Host: "127.0.0.1", QUIC: dialTestConfig, DialTimeout: -1},
		{Command: helper.command, Host: "127.0.0.1"},
		{Command: helper.command, Host: "127.0.0.1", QUIC: quic.Config{Protocol: "test/1", ServerName: "x", MaxIdleTimeout: -1}},
	} {
		_, err := Dial(context.Background(), o)
		require.Error(t, err)
		require.NoFileExists(t, helper.pidFile)
	}
}
