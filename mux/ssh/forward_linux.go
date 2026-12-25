package ssh

import "syscall"

// forwardAttr takes ssh away from the terminal and ends it with this process.
func forwardAttr() *syscall.SysProcAttr {
	return &syscall.SysProcAttr{Setsid: true, Pdeathsig: syscall.SIGTERM}
}
