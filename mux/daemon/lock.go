//go:build linux || darwin

package daemon

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"syscall"
	"time"

	"bnema.dev/libnefer/mux/safedir"
)

// ErrBusy reports that the lifetime lock is held.
var ErrBusy = errors.New("daemon: lifetime lock is held")

// Owner holds the lifetime lock until Release.
type Owner struct {
	file *os.File
	path string
	once sync.Once
	err  error
}

// TryAcquire takes the lifetime lock on the file at path without waiting, and
// returns ErrBusy when it is held. The directory of path is created private, or
// must already be so. The file is created with mode 0600 and never removed; an
// existing one must be a regular file without group or other access.
func TryAcquire(path string) (*Owner, error) {
	if err := safedir.EnsurePrivate(filepath.Dir(path)); err != nil {
		return nil, fmt.Errorf("daemon: securing lock directory: %w", err)
	}

	file, err := openLockFile(path)
	if err != nil {
		return nil, err
	}
	if err := syscall.Flock(int(file.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		closeErr := file.Close()
		if errors.Is(err, syscall.EWOULDBLOCK) || errors.Is(err, syscall.EAGAIN) {
			return nil, errors.Join(ErrBusy, closeErr)
		}
		return nil, errors.Join(fmt.Errorf("daemon: locking %s: %w", path, err), closeErr)
	}
	return &Owner{file: file, path: path}, nil
}

// openLockFile opens the lock inode without following a symlink and refuses to
// trust anything that is not a regular, owner-only file.
//
// O_NOFOLLOW makes a symlinked lock path fail closed with ELOOP instead of
// flocking the link target, and the fstat check fails closed on a directory,
// FIFO, device, or a file with group/other access, so a path another user could
// plant can never become the lifetime lock. Only group and other access is
// refused: an owner-only file is trusted regardless of the exact owner bit
// pattern, so a lock created under a restrictive umask (or normalized by a
// different tool) is never a permanent, unrecoverable startup failure. A newly
// created lock is additionally chmodded to 0600 so a permissive umask can never
// leave group/other bits behind. The failure is reported as an ordinary error,
// never ErrBusy.
func openLockFile(path string) (*os.File, error) {
	fd, err := syscall.Open(path, syscall.O_CREAT|syscall.O_EXCL|syscall.O_RDWR|syscall.O_CLOEXEC|syscall.O_NOFOLLOW, 0o600)
	created := err == nil
	if err != nil {
		if !errors.Is(err, syscall.EEXIST) {
			if errors.Is(err, syscall.ELOOP) {
				return nil, fmt.Errorf("daemon: %s is a symlink", path)
			}
			return nil, fmt.Errorf("daemon: opening %s: %w", path, err)
		}
		fd, err = syscall.Open(path, syscall.O_RDWR|syscall.O_CLOEXEC|syscall.O_NOFOLLOW, 0)
		if err != nil {
			if errors.Is(err, syscall.ELOOP) {
				return nil, fmt.Errorf("daemon: %s is a symlink", path)
			}
			return nil, fmt.Errorf("daemon: opening %s: %w", path, err)
		}
	}
	file := os.NewFile(uintptr(fd), path)
	if created {
		if err := syscall.Fchmod(fd, 0o600); err != nil {
			return nil, errors.Join(fmt.Errorf("daemon: chmod %s: %w", path, err), file.Close())
		}
	}
	info, err := file.Stat()
	if err != nil {
		return nil, errors.Join(fmt.Errorf("daemon: stat %s: %w", path, err), file.Close())
	}
	if !info.Mode().IsRegular() {
		return nil, errors.Join(fmt.Errorf("daemon: %s is not a regular file", path), file.Close())
	}
	if info.Mode().Perm()&0o077 != 0 {
		return nil, errors.Join(fmt.Errorf("daemon: %s has permissions %04o, want owner-only", path, info.Mode().Perm()), file.Close())
	}
	return file, nil
}

// Acquire waits for the lifetime lock on the file at path, trying every retry
// (at least 1 ms), until it gets it or ctx ends. Only a held lock is retried:
// other errors are returned at once. See TryAcquire for the file.
func Acquire(ctx context.Context, path string, retry time.Duration) (*Owner, error) {
	if retry <= 0 {
		retry = time.Millisecond
	}
	for {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		owner, err := TryAcquire(path)
		if err == nil {
			return owner, nil
		}
		if !errors.Is(err, ErrBusy) {
			return nil, err
		}
		if err := wait(ctx, retry); err != nil {
			return nil, err
		}
	}
}

// Release unlocks and closes the lock exactly once; later calls return the
// result of the first. It does nothing on a nil Owner.
func (o *Owner) Release() error {
	if o == nil {
		return nil
	}
	o.once.Do(func() {
		if o.file == nil {
			return
		}
		unlockErr := syscall.Flock(int(o.file.Fd()), syscall.LOCK_UN)
		closeErr := o.file.Close()
		if unlockErr != nil {
			unlockErr = fmt.Errorf("daemon: unlocking %s: %w", o.path, unlockErr)
		}
		if closeErr != nil {
			closeErr = fmt.Errorf("daemon: closing %s: %w", o.path, closeErr)
		}
		o.err = errors.Join(unlockErr, closeErr)
	})
	return o.err
}
