//go:build linux

package pty

import "syscall"

// prepareMaster puts the master in non-blocking mode, which makes os.NewFile
// register it with the runtime poller: Close then unblocks a pending Read, even
// while another process keeps the terminal open.
func prepareMaster(fd int) error {
	return syscall.SetNonblock(fd, true)
}
