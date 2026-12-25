//go:build darwin

package pty

import (
	"errors"
	"os"
	"os/exec"

	"golang.org/x/sys/unix"
)

// The master is outside the runtime poller, so a pending Read cannot be ended
// when the child exits.
const canEndReadAtExit = false

// waitExit returns once the child has exited, without reaping it: its process
// number stays its own, and cancelling the context of Start still reaches its
// group, until Close. Without a kqueue it reaps the child instead. It waits in
// a system call: its goroutine holds a thread.
func waitExit(cmd *exec.Cmd) {
	if err := awaitExit(cmd.Process.Pid); err != nil {
		_ = cmd.Wait()
	}
}

func awaitExit(pid int) error {
	queue, err := unix.Kqueue()
	if err != nil {
		return err
	}
	defer func() { _ = unix.Close(queue) }()
	var change unix.Kevent_t
	unix.SetKevent(&change, pid, unix.EVFILT_PROC, unix.EV_ADD)
	change.Fflags = unix.NOTE_EXIT
	changes, events := []unix.Kevent_t{change}, make([]unix.Kevent_t, 1)
	for {
		n, err := unix.Kevent(queue, changes, events, nil)
		switch {
		case errors.Is(err, unix.EINTR):
		case errors.Is(err, unix.ESRCH): // it has exited already
			return nil
		case err != nil:
			return err
		case n > 0:
			if events[0].Flags&unix.EV_ERROR != 0 && unix.Errno(events[0].Data) != unix.ESRCH {
				return unix.Errno(events[0].Data)
			}
			return nil
		}
	}
}

type drain struct{}

func newDrain(*os.File) *drain { return nil }

func (*drain) read([]byte) (int, error) { return 0, os.ErrInvalid }
