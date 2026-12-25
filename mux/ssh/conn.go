package ssh

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"os"
	"os/exec"
	"sync"
	"time"

	"bnema.dev/libnefer/mux/frame"
)

const (
	// exitTimeout is how long a child has to exit before it is killed.
	exitTimeout = 3 * time.Second
	// outputDelay limits how long the wait for a finished child keeps reading
	// its standard error, which a process it started can hold open.
	outputDelay = time.Second
)

var (
	// ErrCommand reports a Command without a Path.
	ErrCommand = errors.New("ssh: invalid command")
	// ErrExit reports a command that did not end cleanly. The error also wraps
	// the cause, an *exec.ExitError when the command ran and failed.
	ErrExit = errors.New("ssh: command exited")
)

// Conn exchanges messages over a pair of streams, framed as by package frame,
// whose errors it returns. Its methods are safe for concurrent use.
type Conn struct {
	framer *frame.Framer
	close  func() error
	// exit, if set, returns how the far end finished once its stream ended.
	exit         func() error
	readerCloser io.Closer
	writerCloser io.Closer
	done         chan struct{}
	closeOnce    sync.Once
	closeErr     error
}

// NewConn returns a Conn that reads from r and writes to w. Close closes r and
// w when they are io.Closers, except the process' own stdin and stdout, then
// calls close, which may be nil.
//
// A reader that cannot be closed stays in use after Close until its pending
// Read returns. A writer that cannot be closed makes Close wait for its pending
// Write.
func NewConn(r io.Reader, w io.Writer, close func() error) *Conn {
	return newConn(r, w, close, nil)
}

func newConn(r io.Reader, w io.Writer, closeFn, exit func() error) *Conn {
	c := &Conn{close: closeFn, exit: exit, done: make(chan struct{})}
	if file, ok := r.(*os.File); ok && file == os.Stdin {
		r = newStdinReader(file, c.done)
	} else if closer, ok := r.(io.Closer); ok {
		c.readerCloser = closer
	} else {
		r = &unownedReader{r: r, done: c.done}
	}
	if file, ok := w.(*os.File); !ok || file != os.Stdout {
		if closer, ok := w.(io.Closer); ok {
			c.writerCloser = closer
		}
	}
	c.framer = frame.NewFramer(r, w, c.closeStreams)
	return c
}

// Options tune Dial.
type Options struct {
	// Logger receives the failure of the command, with what it wrote to
	// standard error. Nil means no logs.
	Logger *slog.Logger
}

// Dial starts cmd without a shell and returns a Conn over its standard input
// and output.
//
// ctx limits the start only: the command then runs until Close, which ends it
// and waits for it. A command that does not exit within 3 seconds is killed.
//
// When the output of the command ends, Recv returns an error matching ErrExit
// if the command failed. The errors never hold what it wrote to standard error.
func Dial(ctx context.Context, cmd Command, o Options) (*Conn, error) {
	if cmd.Path == "" {
		return nil, ErrCommand
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	// Not CommandContext: ctx must not end a started command.
	child := exec.Command(cmd.Path, cmd.Args...)
	stdin, err := child.StdinPipe()
	if err != nil {
		return nil, fmt.Errorf("ssh: stdin pipe: %w", err)
	}
	stdout, err := child.StdoutPipe()
	if err != nil {
		_ = stdin.Close()
		return nil, fmt.Errorf("ssh: stdout pipe: %w", err)
	}
	stderr := NewStderr(0)
	child.Stderr = stderr
	child.WaitDelay = outputDelay
	if err := child.Start(); err != nil {
		_ = stdin.Close()
		return nil, fmt.Errorf("ssh: start %s: %w", cmd.Path, err)
	}
	waiter := &processWaiter{cmd: child, stdin: stdin, stderr: stderr, timeout: exitTimeout, log: o.Logger}
	c := newConn(stdout, stdin, waiter.close, waiter.exit)
	if err := ctx.Err(); err != nil {
		_ = c.Close()
		return nil, err
	}
	return c, nil
}

// Send copies payload and returns once it is written. An empty payload and one
// larger than frame.AbsoluteLimit are refused.
func (c *Conn) Send(payload []byte) error { return c.framer.Send(payload) }

// Recv returns the next message, which the caller owns. The end of the stream is
// io.EOF between two messages and io.ErrUnexpectedEOF inside one, unless the
// command failed: see Dial.
func (c *Conn) Recv() ([]byte, error) {
	payload, err := c.framer.Recv()
	if err != nil {
		return nil, c.mapEOF(err)
	}
	return payload, nil
}

// RecvBounded is Recv for a message of at most limit bytes. A larger one is
// refused with frame.ErrTooLarge before its body is read.
func (c *Conn) RecvBounded(limit uint64) ([]byte, error) {
	payload, err := c.framer.RecvBounded(limit)
	if err != nil {
		return nil, c.mapEOF(err)
	}
	return payload, nil
}

// mapEOF replaces the end of the stream, between or inside messages, with the
// failure of the far end if there is one.
func (c *Conn) mapEOF(err error) error {
	if c.exit == nil || (!errors.Is(err, io.EOF) && !errors.Is(err, io.ErrUnexpectedEOF)) {
		return err
	}
	if exitErr := c.exit(); exitErr != nil {
		return exitErr
	}
	return err
}

// Close releases blocked calls and closes the connection. Later calls return
// the result of the first.
func (c *Conn) Close() error {
	c.closeOnce.Do(func() {
		close(c.done)
		c.closeErr = c.framer.Close()
	})
	return c.closeErr
}

// closeStreams is the closer of the framer. It closes the owned streams before
// waiting for the far end, so that blocked reads and writes return.
func (c *Conn) closeStreams() error {
	var writeErr, readErr, closeErr error
	if c.writerCloser != nil {
		writeErr = c.writerCloser.Close()
	}
	if c.readerCloser != nil {
		readErr = c.readerCloser.Close()
	}
	if c.close != nil {
		closeErr = c.close()
	}
	// Waiting for a child closes its pipes, and r and w can be one connection,
	// so a stream can be closed already.
	for _, err := range []error{closeErr, readErr, writeErr} {
		if err != nil && !errors.Is(err, os.ErrClosed) && !errors.Is(err, net.ErrClosed) {
			return err
		}
	}
	return nil
}

type readResult struct {
	data []byte
	err  error
}

// unownedReader lets Close release a Read of a reader that cannot be closed.
// The goroutine of that Read lasts until the reader returns.
type unownedReader struct {
	r    io.Reader
	done <-chan struct{}
}

func (r *unownedReader) Read(dst []byte) (int, error) {
	select {
	case <-r.done:
		return 0, io.ErrClosedPipe
	default:
	}
	result := make(chan readResult, 1)
	size := len(dst)
	go func() {
		buf := make([]byte, size)
		n, err := r.r.Read(buf)
		result <- readResult{data: buf[:n], err: err}
	}()
	select {
	case <-r.done:
		return 0, io.ErrClosedPipe
	case result := <-result:
		select {
		case <-r.done:
			return 0, io.ErrClosedPipe
		default:
		}
		copy(dst, result.data)
		return len(result.data), result.err
	}
}

// processWaiter waits once for a child and keeps the outcome.
type processWaiter struct {
	cmd     *exec.Cmd
	stdin   io.Closer
	stderr  *Stderr
	timeout time.Duration
	log     *slog.Logger

	once sync.Once
	err  error
}

func (w *processWaiter) close() error {
	_ = w.stdin.Close()
	return w.wait(w.timeout)
}

func (w *processWaiter) exit() error { return w.wait(exitTimeout) }

// wait must run only once a stdout pipe is no longer read, as os/exec requires:
// after Recv saw its end, or after Close closed it. A timeout of zero or less
// waits without a limit.
func (w *processWaiter) wait(timeout time.Duration) error {
	w.once.Do(func() {
		waited := make(chan error, 1)
		go func() { waited <- w.cmd.Wait() }()
		var expired <-chan time.Time // never fires without a limit
		if timeout > 0 {
			expired = time.After(timeout)
		}
		var err error
		select {
		case err = <-waited:
		case <-expired:
			_ = w.cmd.Process.Kill()
			err = <-waited
		}
		// ErrWaitDelay: the command succeeded, but a process it started still
		// holds its standard error.
		if err == nil || errors.Is(err, exec.ErrWaitDelay) {
			return
		}
		if w.log != nil {
			attrs := []any{"err", err}
			if text := w.stderr.String(); text != "" {
				attrs = append(attrs, "stderr", text)
			}
			w.log.Warn("ssh exited non-cleanly", attrs...)
		}
		w.err = fmt.Errorf("%w: %w", ErrExit, err)
	})
	return w.err
}
