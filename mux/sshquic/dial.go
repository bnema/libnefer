// Package sshquic opens a QUIC connection to a host that the user can reach with
// SSH. A command run through SSH starts a server on the remote host and prints
// its one-time credentials; the connection then goes directly to that server.
// SSH decides who may connect, and does not carry the traffic: the firewall of
// the remote host must let the server's UDP port through.
package sshquic

import (
	"context"
	"errors"
	"fmt"
	"net"
	"os/exec"
	"strconv"
	"strings"
	"time"

	"bnema.dev/libnefer/mux/quic"
	"bnema.dev/libnefer/mux/ssh"
)

const (
	defaultReadyTimeout = 30 * time.Second
	// outputDelay limits how long the wait for a finished command keeps reading
	// its standard error, which a process it started can hold open.
	outputDelay = 2 * time.Second
	// exitTimeout is how long the command has to exit once its readiness is read.
	// The credentials live 15 s from their creation, which is earlier, so they
	// have expired by then, whatever the two clocks say.
	exitTimeout = 15 * time.Second
	// killTimeout bounds the wait for a killed command.
	killTimeout = 30 * time.Second
)

// Stage is the part of Dial that failed.
type Stage string

const (
	// StageBootstrap covers the command, from its start to its exit.
	StageBootstrap Stage = "bootstrap"
	// StageDial covers the QUIC connection.
	StageDial Stage = "quic_dial"
)

// Error reports why Dial failed. Its text contains neither the credentials nor
// what the command wrote to standard error.
type Error struct {
	Stage Stage
	// Action is the step that failed, such as "read bootstrap readiness".
	Action string
	// Stderr is the end of what the command wrote to standard error, without
	// control characters. It is set only when the command gave no valid
	// readiness or failed after giving it.
	Stderr string
	// Failure is the cause that ssh gave, set when Stderr is. It is found in more
	// text than Stderr holds.
	Failure ssh.Failure
	// Err is the cause. It wraps a *quic.DialError when no address answered, and
	// an *exec.ExitError when the command failed after giving its readiness. It
	// never matches ssh.ErrExit.
	Err error
}

func (e *Error) Error() string { return fmt.Sprintf("sshquic: %s: %v", e.Action, e.Err) }

func (e *Error) Unwrap() error { return e.Err }

// Options describe the connection to open.
type Options struct {
	// Command starts the remote server, usually an ssh.RemoteCommand. It prints
	// one readiness line on standard output, then exits within 15 s and leaves
	// the server running. Its standard input is empty.
	Command ssh.Command
	// Host is the ssh target, such as "user@host" or "ssh://user@host:port". Dial
	// connects to this host when the address given in the readiness is absent or
	// does not answer. It is resolved without the ssh configuration, so an alias
	// defined there is not known.
	Host string
	// QUIC must have the Protocol of the remote server.
	QUIC quic.Config
	// ReadyTimeout limits the wait for the readiness line, which includes an SSH
	// login prompt. Zero means 30 s.
	ReadyTimeout time.Duration
	// DialTimeout limits the QUIC connection. Zero means 15 s.
	DialTimeout time.Duration
}

// Dial runs the command, reads the credentials it prints and connects to the
// remote server. ctx bounds the whole call, and does not affect the connection
// once Dial has returned.
//
// The command has always ended when Dial returns. After a valid readiness line it
// has 15 s to exit by itself, unless ctx ends first; the credentials would have
// expired by then. It is killed otherwise. Every failure is an *Error, except
// invalid options, which are refused before anything starts.
func Dial(ctx context.Context, o Options) (*quic.Conn, error) {
	switch {
	case o.Command.Path == "":
		return nil, ssh.ErrCommand
	case o.Host == "":
		return nil, errors.New("sshquic: empty host")
	case o.ReadyTimeout < 0 || o.DialTimeout < 0:
		return nil, errors.New("sshquic: negative timeout")
	}
	if err := o.QUIC.Validate(); err != nil {
		return nil, err
	}
	readiness, err := bootstrap(ctx, o, exitTimeout)
	if err != nil {
		return nil, err
	}
	addr, err := peerAddr(o.Host, readiness.Port)
	if err != nil {
		return nil, &Error{Stage: StageDial, Action: "resolve QUIC peer", Err: err}
	}
	conn, err := quic.Dial(ctx, addr, readiness, o.QUIC, o.DialTimeout)
	if err != nil {
		return nil, &Error{Stage: StageDial, Action: "dial bootstrap QUIC", Err: err}
	}
	return conn, nil
}

// bootstrap runs the command to its end, at most exitLimit after its readiness,
// which it returns.
func bootstrap(ctx context.Context, o Options, exitLimit time.Duration) (quic.Readiness, error) {
	stderr := ssh.NewStderr(0)
	cmd := exec.CommandContext(ctx, o.Command.Path, o.Command.Args...)
	cmd.Stderr = stderr
	cmd.WaitDelay = outputDelay
	fail := func(action string, err error) (quic.Readiness, error) {
		return quic.Readiness{}, &Error{Stage: StageBootstrap, Action: action, Err: err}
	}
	// failed also reports the end of ctx, which kills the command: the cause can
	// then be only that the command was killed or that its output ended.
	failed := func(action string, err error) (quic.Readiness, error) {
		if ctxErr := ctx.Err(); ctxErr != nil && !errors.Is(err, ctxErr) {
			err = fmt.Errorf("%w: %w", ctxErr, err)
		}
		return quic.Readiness{}, &Error{Stage: StageBootstrap, Action: action, Stderr: stderr.String(), Failure: stderr.Failure(), Err: err}
	}

	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return fail("bootstrap stdout", err)
	}
	if err := cmd.Start(); err != nil {
		return fail("start bootstrap", err)
	}

	timeout := o.ReadyTimeout
	if timeout == 0 {
		timeout = defaultReadyTimeout
	}
	readyCtx, cancel := context.WithTimeout(ctx, timeout)
	readiness, err := quic.ReadReadiness(readyCtx, stdout)
	cancel()
	if err != nil {
		kill(cmd) // first, so that stderr is complete
		return failed("read bootstrap readiness", err)
	}
	// The command may still be detaching the server, so it is not killed. The
	// server can keep the standard error open: that is not a failure.
	if err := waitExit(cmd, exitLimit); err != nil && !errors.Is(err, exec.ErrWaitDelay) {
		return failed("reap bootstrap", err)
	}
	return readiness, nil
}

// waitExit waits for cmd and kills it after limit. A command that exited in time
// is never reported as late, even if its standard error is still held.
func waitExit(cmd *exec.Cmd, limit time.Duration) error {
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	timer := time.NewTimer(limit)
	defer timer.Stop()
	select {
	case err := <-done:
		return err
	case <-timer.C:
	}
	exited := cmd.Process.Kill() != nil // it was already waited for
	timer.Reset(killTimeout)
	select {
	case err := <-done:
		if exited || err == nil || errors.Is(err, exec.ErrWaitDelay) {
			return err
		}
		return fmt.Errorf("the command did not exit: %w: %w", context.DeadlineExceeded, err)
	case <-timer.C:
		return fmt.Errorf("the command did not end when killed: %w", context.DeadlineExceeded)
	}
}

// kill ends a started command and waits for it. The wait is bounded, because a
// process blocked in the kernel does not die at once.
func kill(cmd *exec.Cmd) {
	_ = waitExit(cmd, 0)
}

// peerAddr returns the address of port on the host of an ssh target. It drops
// the user, the ssh port, the brackets of an IPv6 address and the "ssh://" that
// ssh accepts before all of them.
func peerAddr(target string, port int) (string, error) {
	if port <= 0 || port > 65535 {
		return "", fmt.Errorf("invalid bootstrap port %d", port)
	}
	if rest, ok := strings.CutPrefix(target, "ssh://"); ok {
		target = strings.TrimSuffix(rest, "/")
	}
	host := target[strings.LastIndexByte(target, '@')+1:]
	if h, _, err := net.SplitHostPort(host); err == nil {
		host = h
	}
	host = strings.TrimPrefix(strings.TrimSuffix(host, "]"), "[")
	if host == "" {
		return "", errors.New("empty bootstrap host")
	}
	return net.JoinHostPort(host, strconv.Itoa(port)), nil
}
