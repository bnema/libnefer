//go:build darwin

package pty

// prepareMaster leaves the master in blocking mode, outside the runtime poller.
// A pending Read therefore occupies a thread and returns only once every process
// holding the terminal has closed it, even after Close.
func prepareMaster(int) error {
	return nil
}
