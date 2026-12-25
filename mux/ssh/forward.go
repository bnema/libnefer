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
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"bnema.dev/libnefer/mux/daemon"
	"bnema.dev/libnefer/mux/unixsock"
)

// ErrForwardPath reports a socket path that ssh cannot be given.
var ErrForwardPath = errors.New("ssh: invalid socket path to forward")

const (
	// readyMark is what the ssh of ForwardCommand prints once it has set up its
	// forwardings.
	readyMark = "libnefer-forward-ready"
	// pathLimit is the longest socket path that ssh takes, on both sides.
	pathLimit = len(syscall.RawSockaddrUnix{}.Path) - 1
)

// ForwardCommand returns the ssh command that forwards the Unix socket local of
// this machine to the Unix socket remote of target, without running a remote
// command. Only the user can use the local socket. The command keeps its own
// connection, even when the user shares connections with ControlMaster.
//
// Both paths must be absolute, so a leading "~" is refused; elsewhere it is an
// ordinary character, as are colons, spaces, "%" and backslashes. "${" is
// refused because ssh expands it and offers no way to escape it. A path holds at
// most 107 bytes, 103 on macOS, where "%" counts twice. The error matches
// ErrForwardPath.
//
// Other forwardings that the OpenSSH configuration sets for target are made as
// well. One that fails, this one included, does not end the command: Forward
// checks the local socket. The LocalCommand of the configuration is replaced.
// It needs OpenSSH 8.7 or later.
func ForwardCommand(target string, o CommandOptions, local, remote string) (Command, error) {
	for _, path := range []string{local, remote} {
		// ssh measures the path with its "%" still escaped.
		length := len(path) + strings.Count(path, "%")
		if !filepath.IsAbs(path) || length > pathLimit || strings.Contains(path, "${") || strings.ContainsRune(path, 0) {
			return Command{}, fmt.Errorf("%w: %q", ErrForwardPath, path)
		}
	}
	args := append([]string{"-N", "-T"}, o.args()...)
	for _, option := range []string{
		// A forwarding of the configuration that fails, such as a port already
		// taken, must not prevent this one.
		"ExitOnForwardFailure=no",
		"StreamLocalBindMask=0177",
		"StreamLocalBindUnlink=no",
		// A master connection would own the forwarding and outlive this command.
		"ControlMaster=no",
		"ControlPath=none",
		// The configuration must not detach ssh or drop the forwarding.
		"ForkAfterAuthentication=no",
		"ClearAllForwardings=no",
		// ssh runs the local command once it has set up its forwardings.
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
	owner  *daemon.Owner // of local, until ssh is gone
	// ready is closed when ssh listens, done when ssh is gone.
	ready, done chan struct{}
	stopped     atomic.Bool
	// err is set before done is closed.
	err error

	mu sync.Mutex
	// reaping is set before ssh is waited for: from then on its number, which
	// is also the one of its group, can be reused.
	reaping bool
}

// Forward starts cmd, made by ForwardCommand for the same local, and returns
// once the local socket accepts connections. The remote socket is only reached
// when a client connects: a missing one closes that connection.
//
// local is removed first if it is a socket that nobody listens on, as a killed
// process leaves it. A socket in use is unixsock.ErrInUse and another file is
// unixsock.ErrForeignPath. The directory of local is created private, or must
// already be so. The files local + ".owner", which one Forward holds at a time,
// and local + ".lock" stay there.
//
// ctx limits the start only: ssh then runs until Close or its own failure. Give
// it a deadline: with a $SHELL that refuses commands, such as nologin, ssh never
// says it is ready. When ssh ends before it is ready, or does not forward local,
// the error is a *ForwardError.
//
// ssh has no terminal, so Ctrl+C does not reach it and it cannot prompt there:
// it asks through SSH_ASKPASS, or not at all with BatchMode. The processes it
// starts, such as a proxy, end with it. On Linux ssh also ends when this process
// dies, without the guarantee for those processes. It detects a lost connection
// as the OpenSSH configuration says, for instance with ServerAliveInterval.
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
	// ssh says it is ready even when it could not bind local, so no other Forward
	// may use the path meanwhile.
	owner, err := daemon.TryAcquire(local + ".owner")
	if errors.Is(err, daemon.ErrBusy) {
		err = unixsock.ErrInUse
	}
	if err == nil {
		if err = removeStale(local); err != nil {
			_ = owner.Release()
		}
	}
	if err != nil {
		return nil, fmt.Errorf("ssh: forward: %w", err)
	}

	f := &Forwarding{local: local, owner: owner, ready: make(chan struct{}), done: make(chan struct{})}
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
	// A stale socket was removed before the start, so this one is new.
	if info, err := os.Lstat(local); err != nil || info.Mode()&fs.ModeSocket == 0 {
		if err := f.Close(); err != nil {
			return nil, err // ssh ended by itself
		}
		return nil, f.failure(fmt.Errorf("%w: local socket not forwarded", ErrExit), o)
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
	if err != nil {
		_ = f.owner.Release()
		started <- err
		return
	}
	started <- nil
	defer close(f.done)
	defer func() { _ = f.owner.Release() }()

	// Until ssh is waited for, its group cannot be another one: end what ssh
	// leaves in it, then give up the number.
	pid := f.waiter.cmd.Process.Pid
	exited := awaitExit(pid)
	f.mu.Lock()
	if exited {
		_ = syscall.Kill(-pid, syscall.SIGKILL)
	}
	f.reaping = true
	f.mu.Unlock()

	err = f.waiter.wait(0)
	// What stays behind is removed by the next Forward.
	_ = removeStale(f.local)
	if f.stopped.Load() {
		return
	}
	if err == nil {
		err = ErrExit // ssh is not meant to end by itself
	}
	f.err = f.failure(err, o)
}

// failure logs and returns err with what ssh wrote to standard error.
func (f *Forwarding) failure(err error, o Options) *ForwardError {
	stderr := f.waiter.stderr
	if o.Logger != nil {
		o.Logger.Warn("ssh forwarding ended", "err", err, "stderr", stderr.String())
	}
	return &ForwardError{Failure: stderr.Failure(), Stderr: stderr.String(), err: err}
}

// signal sends sig to ssh and to the processes of its group.
func (f *Forwarding) signal(sig syscall.Signal) {
	process := f.waiter.cmd.Process
	f.mu.Lock()
	defer f.mu.Unlock()
	// Both fail only when the processes are already gone.
	if !f.reaping {
		_ = syscall.Kill(-process.Pid, sig)
	}
	// Safe after the wait too.
	_ = process.Signal(sig)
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

// Close ends ssh and the processes of its group, waits for ssh and removes the
// local socket, unless another process listens there by then. An ssh that does
// not exit within 3 seconds is killed. It returns Err.
func (f *Forwarding) Close() error {
	select {
	case <-f.done:
		return f.err
	default:
	}
	f.stopped.Store(true)
	f.signal(syscall.SIGTERM)
	select {
	case <-f.done:
	case <-time.After(exitTimeout):
		f.signal(syscall.SIGKILL)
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
