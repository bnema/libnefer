//go:build !linux

package ssh

import "syscall"

// forwardAttr takes ssh away from the terminal.
func forwardAttr() *syscall.SysProcAttr { return &syscall.SysProcAttr{Setsid: true} }
