package ssh

import (
	"errors"
	"syscall"

	"golang.org/x/sys/unix"
)

// forwardAttr takes ssh away from the terminal and ends it with this process.
func forwardAttr() *syscall.SysProcAttr {
	return &syscall.SysProcAttr{Setsid: true, Pdeathsig: syscall.SIGTERM}
}

// awaitExit returns true once the child pid has exited, without waiting for it.
func awaitExit(pid int) bool {
	for {
		var info unix.Siginfo
		err := unix.Waitid(unix.P_PID, pid, &info, unix.WEXITED|unix.WNOWAIT, nil)
		if !errors.Is(err, unix.EINTR) {
			return err == nil
		}
	}
}
