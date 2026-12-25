//go:build linux || darwin

package pty

// The package drives /dev/ptmx directly and delegates slave preparation to
// rawterm rather than depending on a third-party pty package, keeping the
// dependency surface at the standard library alone.

import (
	"context"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"os/exec"
	"sync"
	"syscall"
	"time"

	"bnema.dev/libnefer/mux/rawterm"
)

// killGracePeriod is how long Close waits for a signalled child to exit before
// escalating from SIGHUP to SIGKILL.
const killGracePeriod = 2 * time.Second

// Size is a terminal size. Zero pixel dimensions mean unknown. No dimension may
// exceed 65535, and Cols and Rows may not be negative.
type Size struct{ Cols, Rows, PixelWidth, PixelHeight int }

// normalizePixels clears partial or negative pixel dimensions. Pixel size is
// optional as a pair; retaining only one axis would give the terminal and its
// queries a geometry nobody ever reported.
func (s Size) normalizePixels() Size {
	if s.PixelWidth <= 0 || s.PixelHeight <= 0 {
		s.PixelWidth, s.PixelHeight = 0, 0
	}
	return s
}

// validate rejects dimensions the kernel's 16-bit fields would silently wrap.
// It expects normalized pixel dimensions.
func (s Size) validate() error {
	for _, v := range []int{s.Cols, s.Rows, s.PixelWidth, s.PixelHeight} {
		if v < 0 || v > math.MaxUint16 {
			return fmt.Errorf("pty: size %+v out of range", s)
		}
	}
	return nil
}

// Options describes the program to start.
//
// The package never picks TERM nor a fallback directory: the child gets exactly
// the environment and directory described here, so the caller chooses both.
type Options struct {
	Command string
	Args    []string
	Env     []string // nil inherits the current environment
	Dir     string   // as in exec.Cmd
	Size    Size     // applied before the child starts, when Cols and Rows are positive
}

// PTY is a running child attached to the master end of a pseudo-terminal.
type PTY struct {
	master *os.File
	cmd    *exec.Cmd

	closeOnce sync.Once
	closeErr  error
}

// Start runs a program attached to a freshly allocated pseudo-terminal and
// returns the master side. Cancelling ctx kills the child's process group; the
// caller must still call Close to reap the child and release the master.
func Start(ctx context.Context, o Options) (*PTY, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	size := o.Size.normalizePixels()
	if err := size.validate(); err != nil {
		return nil, err
	}
	masterFd, err := syscall.Open("/dev/ptmx", syscall.O_RDWR|syscall.O_NOCTTY|syscall.O_CLOEXEC, 0)
	if err != nil {
		return nil, fmt.Errorf("pty: open /dev/ptmx: %w", err)
	}

	// Own the master fd until Start succeeds; close it on every error path.
	ok := false
	defer func() {
		if !ok {
			_ = syscall.Close(masterFd)
		}
	}()

	if err := prepareMaster(masterFd); err != nil {
		return nil, fmt.Errorf("pty: prepare master: %w", err)
	}

	slave, err := rawterm.PreparePty(masterFd)
	if err != nil {
		return nil, fmt.Errorf("pty: prepare pty: %w", err)
	}
	// The child dups the slave into its std fds and holds its own copies, so the
	// parent always drops the slave once Start has run (or on any error).
	defer func() { _ = slave.Close() }()

	// Set the initial window size on the master before starting so the child's
	// very first size query already reflects it.
	if size.Cols > 0 && size.Rows > 0 {
		if err := setSize(masterFd, size); err != nil {
			return nil, fmt.Errorf("pty: initial TIOCSWINSZ: %w", err)
		}
	}

	cmd := exec.CommandContext(ctx, o.Command, o.Args...)
	cmd.Env = o.Env
	cmd.Dir = o.Dir
	cmd.Stdin = slave
	cmd.Stdout = slave
	cmd.Stderr = slave
	cmd.SysProcAttr = &syscall.SysProcAttr{
		// New session (child becomes session and process-group leader) and make
		// the slave its controlling terminal. Ctty is the child-side descriptor
		// index; the slave is wired to fd 0 above, which is also the default.
		Setsid:  true,
		Setctty: true,
		Ctty:    0,
	}
	// CommandContext's default cancellation kills only the direct child. The
	// child leads a process group, so cancellation must target that group too.
	cmd.Cancel = func() error {
		if cmd.Process == nil {
			return os.ErrProcessDone
		}
		if err := signalProcessGroup(cmd.Process.Pid, syscall.SIGKILL); err != nil {
			if errors.Is(err, syscall.ESRCH) {
				return os.ErrProcessDone
			}
			return err
		}
		return nil
	}

	if err := cmd.Start(); err != nil {
		return nil, fmt.Errorf("pty: start %q: %w", o.Command, err)
	}
	ok = true

	return &PTY{
		master: os.NewFile(uintptr(masterFd), "pty-master"),
		cmd:    cmd,
	}, nil
}

// Read returns child output read from the master.
//
// When the child (the last process holding the slave open) exits, the kernel
// makes reads of the master fail with EIO. A gone child is a normal end of
// stream, so EIO is mapped to io.EOF here. Close must still be called. On Linux,
// a Read interrupted by Close returns an error matching os.ErrClosed instead.
func (p *PTY) Read(b []byte) (int, error) {
	n, err := p.master.Read(b)
	if err != nil && errors.Is(err, syscall.EIO) {
		return n, io.EOF
	}
	return n, err
}

// Write sends input bytes to the child via the master.
func (p *PTY) Write(b []byte) (int, error) {
	return p.master.Write(b)
}

// Resize updates the terminal window size, which also delivers SIGWINCH to the
// child's foreground process group. A lone pixel dimension is cleared.
//
// The ioctl goes through SyscallConn rather than os.File.Fd(): on Linux, Fd()
// would flip the master to blocking mode, turning every subsequent Read into a
// thread-parking syscall that Close cannot unblock. Control also pins the fd for
// the duration and fails cleanly, with an error, after Close.
func (p *PTY) Resize(size Size) error {
	size = size.normalizePixels()
	if err := size.validate(); err != nil {
		return err
	}
	rc, err := p.master.SyscallConn()
	if err != nil {
		return fmt.Errorf("pty: resize: %w", err)
	}
	var ioctlErr error
	if err := rc.Control(func(fd uintptr) {
		ioctlErr = setSize(int(fd), size)
	}); err != nil {
		return fmt.Errorf("pty: resize: %w", err)
	}
	return ioctlErr
}

// Pid reports the child process id.
func (p *PTY) Pid() int {
	return p.cmd.Process.Pid
}

// ForegroundPgid reports the process group currently in the foreground for the
// pty's controlling terminal.
func (p *PTY) ForegroundPgid() (int, error) {
	rc, err := p.master.SyscallConn()
	if err != nil {
		return 0, fmt.Errorf("pty: foreground pgid: %w", err)
	}
	var pgid int
	var ioctlErr error
	if err := rc.Control(func(fd uintptr) {
		pgid, ioctlErr = rawterm.ForegroundProcessGroup(int(fd))
	}); err != nil {
		return 0, fmt.Errorf("pty: foreground pgid: %w", err)
	}
	if ioctlErr != nil {
		return 0, fmt.Errorf("pty: foreground pgid: %w", ioctlErr)
	}
	return pgid, nil
}

// Close terminates the child and releases the master. It signals the child's
// process group with SIGHUP, waits up to 2 seconds for it to exit, then
// escalates to SIGKILL. The child is reaped (via cmd.Wait) to avoid a zombie,
// and the master fd is closed last. Close is idempotent: subsequent calls are
// no-ops and return the first result.
//
// Descendants that ignore SIGHUP can survive once the leader exits. Cancelling
// the context given to Start before calling Close SIGKILLs the whole process
// group; processes that left the group are not reached either way.
//
// On Linux, closing the master unblocks a pending Read. On macOS, Read may stay
// blocked while a detached process keeps the terminal open.
func (p *PTY) Close() error {
	p.closeOnce.Do(func() {
		pid := p.cmd.Process.Pid

		// Ignore errors: the child may already be gone.
		_ = signalProcessGroup(pid, syscall.SIGHUP)

		// Reap the child. The exit status is intentionally discarded: there is no
		// Wait method, and "child gone" surfaces to callers as io.EOF on Read.
		reaped := make(chan struct{})
		go func() {
			_ = p.cmd.Wait()
			close(reaped)
		}()

		select {
		case <-reaped:
		case <-time.After(killGracePeriod):
			_ = signalProcessGroup(pid, syscall.SIGKILL)
			<-reaped
		}

		p.closeErr = p.master.Close()
	})
	return p.closeErr
}

// signalProcessGroup signals the process group led by pid. Start creates each
// child as its own session and process-group leader, so a negative pid reaches
// both the command and every descendant that remains in its process group.
func signalProcessGroup(pid int, signal syscall.Signal) error {
	return syscall.Kill(-pid, signal)
}

// setSize applies cell dimensions and any pixel dimensions to the terminal
// referenced by fd. Zero pixel dimensions deliberately preserve the kernel's
// explicit unknown value instead of fabricating a cell-derived size.
func setSize(fd int, size Size) error {
	return rawterm.SetWinsizeFull(fd, rawterm.Winsize{
		Col:    uint16(size.Cols),
		Row:    uint16(size.Rows),
		Xpixel: uint16(size.PixelWidth),
		Ypixel: uint16(size.PixelHeight),
	})
}
