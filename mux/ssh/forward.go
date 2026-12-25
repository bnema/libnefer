package ssh

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"syscall"
	"time"

	"bnema.dev/libnefer/mux/unixsock"
)

// ErrForwardPath reports a socket path that ssh cannot be given.
var ErrForwardPath = errors.New("ssh: invalid socket path to forward")

// readyMark is what the ssh of ForwardCommand prints once it forwards.
const readyMark = "libnefer-forward-ready"

// ForwardCommand returns the ssh command that forwards the Unix socket local of
// this machine to the Unix socket remote of target, without running a remote
// command. Only the user can use the local socket. The command keeps its own
// connection, even when the user shares connections with ControlMaster.
//
// Both paths must be absolute, so a leading "~" is refused; elsewhere it is an
// ordinary character, as are colons, spaces, "%" and backslashes. "${" is
// refused because ssh expands it and offers no way to escape it. The error
// matches ErrForwardPath.
//
// Other forwardings that the OpenSSH configuration sets for target are made as
// well, and one that fails ends the command.
func ForwardCommand(target string, o CommandOptions, local, remote string) (Command, error) {
	for _, path := range []string{local, remote} {
		if !filepath.IsAbs(path) || strings.Contains(path, "${") || strings.ContainsRune(path, 0) {
			return Command{}, fmt.Errorf("%w: %q", ErrForwardPath, path)
		}
	}
	args := append([]string{"-N", "-T"}, o.args()...)
	for _, option := range []string{
		"ExitOnForwardFailure=yes",
		"StreamLocalBindMask=0177",
		"StreamLocalBindUnlink=no",
		// A master connection would own the forwarding and outlive this command.
		"ControlMaster=no",
		"ControlPath=none",
		// The configuration must not detach ssh or drop the forwarding.
		"ForkAfterAuthentication=no",
		"ClearAllForwardings=no",
		// ssh runs the local command once its forwardings listen.
		"PermitLocalCommand=yes",
		"LocalCommand=echo " + readyMark,
	} {
		args = append(args, "-o", option)
	}
	spec := forwardPath(local) + ":" + forwardPath(remote)
	return Command{Path: "ssh", Args: append(args, "-L", spec, "--", target)}, nil
}

// forwardEscaper escapes what -L reads in a path: ":" separates the two sides,
// "\" escapes and "%" starts a token.
var forwardEscaper = strings.NewReplacer(`\`, `\\`, `:`, `\:`, `%`, `%%`)

func forwardPath(path string) string { return forwardEscaper.Replace(path) }

// ForwardError is the failure of ssh, at the start or later. It matches ErrExit.
type ForwardError struct {
	// Failure is why ssh could not reach the host, as far as it tells.
	Failure Failure
	// Stderr is the end of what ssh wrote to standard error. It holds remote
	// text: it is not part of the message, and Failure is what to show.
	Stderr string
	err    error
}

func (e *ForwardError) Error() string { return e.err.Error() }

func (e *ForwardError) Unwrap() error { return e.err }

// Forwarding is a running forwarding. Its methods are safe for concurrent use.
type Forwarding struct {
	waiter *processWaiter
	local  string
	// ready is closed when ssh listens, done when ssh is gone.
	ready, done chan struct{}
	stopped     atomic.Bool
	// err is set before done is closed.
	err error
}

// Forward starts cmd, made by ForwardCommand for the same local, and returns
// once the local socket accepts connections. The remote socket is only reached
// when a client connects: a missing one closes that connection.
//
// local is removed first if it is a socket that nobody listens on, as a killed
// process leaves it. A socket in use is unixsock.ErrInUse and another file is
// unixsock.ErrForeignPath. Removing a socket leaves the file local + ".lock".
//
// ctx limits the start only: ssh then runs until Close or its own failure. When
// ssh ends before it is ready, the error is a *ForwardError.
//
// ssh has no terminal, so Ctrl+C does not reach it and it cannot prompt there:
// it asks through SSH_ASKPASS, or not at all with BatchMode. On Linux it also
// ends when this process dies. It detects a lost connection as the OpenSSH
// configuration says, for instance with ServerAliveInterval.
func Forward(ctx context.Context, cmd Command, local string, o Options) (*Forwarding, error) {
	if cmd.Path == "" {
		return nil, ErrCommand
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if err := removeStale(local); err != nil {
		return nil, fmt.Errorf("ssh: forward: %w", err)
	}

	f := &Forwarding{local: local, ready: make(chan struct{}), done: make(chan struct{})}
	child := exec.Command(cmd.Path, cmd.Args...)
	stderr := NewStderr(0)
	child.Stderr = stderr
	child.Stdout = &markWriter{found: f.ready}
	child.SysProcAttr = forwardAttr()
	child.WaitDelay = outputDelay
	f.waiter = &processWaiter{cmd: child, stderr: stderr}

	started := make(chan error, 1)
	go f.run(started, o)
	if err := <-started; err != nil {
		return nil, fmt.Errorf("ssh: start %s: %w", cmd.Path, err)
	}

	select {
	case <-f.ready:
	case <-f.done:
		// Both can be true: ssh was ready and already ended.
		select {
		case <-f.ready:
		default:
			return nil, f.err
		}
	case <-ctx.Done():
	}
	if err := ctx.Err(); err != nil {
		_ = f.Close()
		return nil, err
	}
	return f, nil
}

// run starts ssh and waits for its end.
func (f *Forwarding) run(started chan<- error, o Options) {
	// Linux sends Pdeathsig when the thread that started the child ends, so
	// this goroutine keeps its thread until the child is gone.
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	err := f.waiter.cmd.Start()
	started <- err
	if err != nil {
		return
	}
	defer close(f.done)

	err = f.waiter.wait(0)
	// What stays behind is removed by the next Forward.
	_ = removeStale(f.local)
	if f.stopped.Load() {
		return
	}
	if err == nil {
		err = ErrExit // ssh is not meant to end by itself
	}
	stderr := f.waiter.stderr
	f.err = &ForwardError{Failure: stderr.Failure(), Stderr: stderr.String(), err: err}
	if o.Logger != nil {
		o.Logger.Warn("ssh forwarding ended", "err", err, "stderr", stderr.String())
	}
}

// Done is closed once ssh is gone, after Close or by itself.
func (f *Forwarding) Done() <-chan struct{} { return f.done }

// Err returns the *ForwardError of an ssh that ended by itself. It is nil while
// ssh runs and when Close ended it.
func (f *Forwarding) Err() error {
	select {
	case <-f.done:
		return f.err
	default:
		return nil
	}
}

// Close ends ssh, waits for it and removes the local socket, unless another
// process listens there by then. An ssh that does not exit within 3 seconds is
// killed. It returns Err.
func (f *Forwarding) Close() error {
	select {
	case <-f.done:
		return f.err
	default:
	}
	f.stopped.Store(true)
	process := f.waiter.cmd.Process
	// Both fail only when the process is already gone.
	_ = process.Signal(syscall.SIGTERM)
	select {
	case <-f.done:
	case <-time.After(exitTimeout):
		_ = process.Kill()
		<-f.done
	}
	return f.err
}

// removeStale removes path if it is a socket that nobody listens on.
func removeStale(path string) error {
	if _, err := os.Lstat(path); errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	listener, err := unixsock.Bind(path)
	if err != nil {
		return err
	}
	return listener.Close() // removes the socket
}

// markWriter closes found once readyMark was written to it, and drops the
// rest. A startup file of the user's shell can write before the mark.
type markWriter struct {
	found chan struct{}
	tail  []byte
	seen  bool
}

func (w *markWriter) Write(p []byte) (int, error) {
	if !w.seen {
		w.tail = append(w.tail, p...)
		if bytes.Contains(w.tail, []byte(readyMark)) {
			w.seen, w.tail = true, nil
			close(w.found)
		} else if cut := len(w.tail) - len(readyMark); cut > 0 {
			w.tail = append(w.tail[:0], w.tail[cut:]...)
		}
	}
	return len(p), nil
}
