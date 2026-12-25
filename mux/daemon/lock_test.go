//go:build linux || darwin

package daemon

import (
	"bufio"
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
	"testing"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/require"
)

// lockPath returns a lock file path in a directory that does not exist yet.
func lockPath(t *testing.T) string {
	t.Helper()
	return filepath.Join(t.TempDir(), "runtime", "lifetime.lock")
}

// real I/O: real files and flock.
func TestTryAcquireFile(t *testing.T) {
	tests := []struct {
		name    string
		prepare func(t *testing.T, path string)
		wantErr string
	}{
		{name: "new file is owner-only"},
		{
			name: "owner-only variant is accepted",
			prepare: func(t *testing.T, path string) {
				require.NoError(t, os.WriteFile(path, nil, 0o600))
				require.NoError(t, os.Chmod(path, 0o700))
			},
		},
		{
			name: "symlink", wantErr: "symlink",
			prepare: func(t *testing.T, path string) {
				target := filepath.Join(t.TempDir(), "target.lock")
				require.NoError(t, os.WriteFile(target, nil, 0o600))
				require.NoError(t, os.Symlink(target, path))
			},
		},
		{
			name: "fifo", wantErr: "not a regular file",
			prepare: func(t *testing.T, path string) { require.NoError(t, syscall.Mkfifo(path, 0o600)) },
		},
		{
			name: "loose permissions", wantErr: "permissions",
			prepare: func(t *testing.T, path string) {
				require.NoError(t, os.WriteFile(path, nil, 0o600))
				require.NoError(t, os.Chmod(path, 0o644))
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			path := lockPath(t)
			if tt.prepare != nil {
				require.NoError(t, os.Mkdir(filepath.Dir(path), 0o700))
				tt.prepare(t, path)
			}
			owner, err := TryAcquire(path)
			if tt.wantErr != "" {
				require.ErrorContains(t, err, tt.wantErr)
				require.NotErrorIs(t, err, ErrBusy)
				return
			}
			require.NoError(t, err)
			require.NoError(t, owner.Release())
			require.NoError(t, owner.Release(), "release is idempotent")
			if tt.prepare == nil {
				info, err := os.Lstat(path)
				require.NoError(t, err)
				require.Equal(t, os.FileMode(0o600), info.Mode())
			}
		})
	}
}

// real I/O: the umask is process state.
func TestTryAcquireNormalizesARestrictiveUmask(t *testing.T) {
	path := lockPath(t)
	require.NoError(t, os.Mkdir(filepath.Dir(path), 0o700))
	previous := syscall.Umask(0o400)
	defer syscall.Umask(previous)

	owner, err := TryAcquire(path)
	require.NoError(t, err)
	defer func() { require.NoError(t, owner.Release()) }()
	info, err := os.Lstat(path)
	require.NoError(t, err)
	require.Equal(t, os.FileMode(0o600), info.Mode().Perm())
}

// real I/O: a lock directory that is a file.
func TestTryAcquireUnavailableDirectory(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "occupied")
	require.NoError(t, os.WriteFile(dir, nil, 0o600))
	_, err := TryAcquire(filepath.Join(dir, "lifetime.lock"))
	require.Error(t, err)
	require.False(t, errors.Is(err, ErrBusy))
}

// real I/O: another process holds the lock.
func TestLockExcludesAnotherProcess(t *testing.T) {
	path := lockPath(t)
	cmd := exec.CommandContext(t.Context(), os.Args[0])
	cmd.Env = append(os.Environ(), helperEnv+"=holder", helperLockEnv+"="+path)
	cmd.Stderr = os.Stderr
	stdin, err := cmd.StdinPipe()
	require.NoError(t, err)
	stdout, err := cmd.StdoutPipe()
	require.NoError(t, err)
	require.NoError(t, cmd.Start())
	defer func() {
		_ = stdin.Close()
		_ = cmd.Wait()
	}()

	line, err := bufio.NewReader(stdout).ReadString('\n')
	require.NoError(t, err)
	require.Equal(t, "locked\n", line)
	_, err = TryAcquire(path)
	require.ErrorIs(t, err, ErrBusy)

	require.NoError(t, stdin.Close())
	require.NoError(t, cmd.Wait())
	owner, err := TryAcquire(path)
	require.NoError(t, err)
	require.NoError(t, owner.Release())
}

func TestAcquireWaits(t *testing.T) {
	tests := []struct {
		name  string
		retry time.Duration
		// releaseAt is when the holder releases the lock; 0 means never.
		releaseAt   time.Duration
		wantElapsed time.Duration
		wantErr     error
	}{
		{name: "until the lock is released", retry: 30 * time.Millisecond, releaseAt: time.Second, wantElapsed: 1020 * time.Millisecond},
		{name: "not more often than every millisecond", retry: time.Nanosecond, releaseAt: 1500 * time.Microsecond, wantElapsed: 2 * time.Millisecond},
		{name: "until the context ends", retry: 30 * time.Millisecond, wantElapsed: time.Minute, wantErr: context.DeadlineExceeded},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				path := lockPath(t)
				holder, err := TryAcquire(path)
				require.NoError(t, err)
				defer func() { require.NoError(t, holder.Release()) }()
				if tt.releaseAt > 0 {
					time.AfterFunc(tt.releaseAt, func() { _ = holder.Release() })
				}
				ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
				defer cancel()

				started := time.Now()
				owner, err := Acquire(ctx, path, tt.retry)

				require.ErrorIs(t, err, tt.wantErr)
				require.Equal(t, tt.wantElapsed, time.Since(started))
				require.NoError(t, owner.Release())
			})
		})
	}
}
