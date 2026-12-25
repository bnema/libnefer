//go:build linux

package pty

import (
	"errors"
	"io"
	"os"
	"os/exec"
	"sync"
	"syscall"

	"golang.org/x/sys/unix"
)

const canEndReadAtExit = true

// maxRest is more than the kernel holds of the output of a terminal, which is
// about 12 KiB.
const maxRest = 256 << 10

// waitExit returns once the child has exited, without reaping it: its process
// number stays its own, and cancelling the context of Start still reaches its
// group, until Close. It waits in a system call: its goroutine holds a thread.
func waitExit(cmd *exec.Cmd) {
	var info unix.Siginfo
	for {
		err := unix.Waitid(unix.P_PID, cmd.Process.Pid, &info, unix.WEXITED|unix.WNOWAIT, nil)
		if !errors.Is(err, unix.EINTR) {
			return
		}
	}
}

// drain reads what waits in a terminal without waiting for more. Its fields
// carry a read to the descriptor without allocating.
type drain struct {
	mu    sync.Mutex
	conn  syscall.RawConn
	do    func(fd uintptr)
	b     []byte
	n     int
	err   error
	total int
	ended bool // read returned io.EOF: nothing more is read
}

func newDrain(master *os.File) *drain {
	// SyscallConn only fails on a nil file.
	conn, _ := master.SyscallConn()
	d := &drain{conn: conn}
	d.do = d.readFd
	return d
}

func (d *drain) readFd(fd uintptr) {
	if d.ended || d.total >= maxRest {
		d.n, d.err = 0, nil
		return
	}
	for {
		d.n, d.err = unix.Read(int(fd), d.b)
		if d.err != unix.EINTR {
			return
		}
	}
}

// read returns io.EOF when nothing waits, and from then on. The kernel delivers
// all that was written before it says so. More than it can hold comes from a
// process that goes on printing: read stops after maxRest of it. Once the master
// is closed, it returns os.ErrClosed.
func (d *drain) read(b []byte) (int, error) {
	if len(b) == 0 {
		return 0, nil
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	d.b = b
	err := d.conn.Control(d.do)
	d.b = nil
	switch {
	case err != nil: // the master is closed
		return 0, os.ErrClosed
	case d.n > 0:
		d.total += d.n
		return d.n, nil
	case d.err == nil, d.err == unix.EAGAIN, d.err == unix.EIO:
		d.ended = true
		return 0, io.EOF
	}
	return 0, d.err
}
