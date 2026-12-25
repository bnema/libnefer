//go:build linux || darwin

package daemon

import (
	"context"
	"errors"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

var errRefused = &fs.PathError{Op: "dial", Path: "daemon.sock", Err: fs.ErrNotExist}

// scenario is the daemon a test dials and starts.
type scenario struct {
	up     atomic.Bool
	starts atomic.Int32
}

func (s *scenario) dial(context.Context) (string, error) {
	if s.up.Load() {
		return "conn", nil
	}
	return "", errRefused
}

// options returns options whose start brings the daemon up 25 ms later.
func (s *scenario) options(t *testing.T) Options[string] {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "runtime")
	return Options[string]{
		LockPath:      filepath.Join(dir, "lifetime.lock"),
		StartLockPath: filepath.Join(dir, "start.lock"),
		Dial:          s.dial,
		Start: func(context.Context) error {
			s.starts.Add(1)
			time.AfterFunc(25*time.Millisecond, func() { s.up.Store(true) })
			return nil
		},
	}
}

// startLock creates the start lock of options with the given age.
func startLock(t *testing.T, options Options[string], age time.Duration) {
	t.Helper()
	require.NoError(t, os.MkdirAll(options.StartLockPath, 0o700))
	// The clock of a synctest bubble is not that of the file system.
	modified := time.Now().Add(-age)
	require.NoError(t, os.Chtimes(options.StartLockPath, modified, modified))
}

func hold(t *testing.T, path string) *Owner {
	t.Helper()
	owner, err := TryAcquire(path)
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, owner.Release()) })
	return owner
}

func TestEnsureReturnsARunningDaemonWithoutTouchingLocks(t *testing.T) {
	var daemon scenario
	daemon.up.Store(true)
	options := daemon.options(t)

	got, err := Ensure(t.Context(), options)

	require.NoError(t, err)
	require.Equal(t, "conn", got)
	require.Zero(t, daemon.starts.Load())
	require.NoDirExists(t, filepath.Dir(options.LockPath))
}

// A dialed value of any type counts, a zero struct or a nil interface included,
// at every place where Ensure dials.
func TestEnsureAcceptsAnyDialedValue(t *testing.T) {
	t.Run("struct", func(t *testing.T) { testDialedValue(t, struct{ n int }{}) })
	t.Run("nil interface", func(t *testing.T) { testDialedValue[error](t, nil) })
	t.Run("nil pointer", func(t *testing.T) { testDialedValue[*int](t, nil) })
}

func testDialedValue[T any](t *testing.T, value T) {
	tests := []struct {
		name string
		// answerAt is the number of the first dial that succeeds.
		answerAt  int
		wantStart int
	}{
		{name: "first dial", answerAt: 1},
		{name: "while waiting", answerAt: 2},
		{name: "before the start", answerAt: 3},
		{name: "after the start", answerAt: 4, wantStart: 1},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				var daemon scenario
				base := daemon.options(t)
				dials, starts := 0, 0
				got, err := Ensure(t.Context(), Options[T]{
					LockPath: base.LockPath, StartLockPath: base.StartLockPath,
					Dial: func(context.Context) (T, error) {
						if dials++; dials < tt.answerAt {
							var zero T
							return zero, errRefused
						}
						return value, nil
					},
					Start: func(context.Context) error { starts++; return nil },
				})
				require.NoError(t, err)
				require.Equal(t, value, got)
				require.Equal(t, tt.answerAt, dials)
				require.Equal(t, tt.wantStart, starts)
			})
		})
	}
}

func TestEnsureTwoStartersStartOneDaemon(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var daemon scenario
		options := daemon.options(t)
		start := options.Start
		var owner *Owner
		var running sync.WaitGroup
		options.Start = func(ctx context.Context) error {
			// The daemon takes its lifetime lock, as a real one does.
			running.Go(func() {
				var err error
				owner, err = Acquire(ctx, options.LockPath, time.Millisecond)
				assert.NoError(t, err)
			})
			return start(ctx)
		}

		var clients sync.WaitGroup
		for range 2 {
			clients.Go(func() {
				got, err := Ensure(t.Context(), options)
				assert.NoError(t, err)
				assert.Equal(t, "conn", got)
			})
		}
		clients.Wait()
		running.Wait()

		require.Equal(t, int32(1), daemon.starts.Load())
		require.NoDirExists(t, options.StartLockPath)
		require.NoError(t, owner.Release())
	})
}

func TestEnsureStartLock(t *testing.T) {
	tests := []struct {
		name       string
		age        time.Duration
		staleAfter time.Duration
		wantStarts int32
		wantErr    error
	}{
		{name: "stale lock is taken over", age: 11 * time.Second, wantStarts: 1},
		{name: "fresh lock is respected", age: 9 * time.Second, wantErr: ErrUnreachable},
		{name: "shorter age", age: 2 * time.Second, staleAfter: time.Second, wantStarts: 1},
		{name: "longer age", age: 11 * time.Second, staleAfter: time.Hour, wantErr: ErrUnreachable},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				var daemon scenario
				options := daemon.options(t)
				options.StaleAfter = tt.staleAfter
				startLock(t, options, tt.age)

				_, err := Ensure(t.Context(), options)

				require.ErrorIs(t, err, tt.wantErr)
				require.Equal(t, tt.wantStarts, daemon.starts.Load())
				if tt.wantErr == nil {
					require.NoDirExists(t, options.StartLockPath)
				} else {
					require.DirExists(t, options.StartLockPath, "another client's lock must stay")
				}
			})
		})
	}
}

func TestEnsureHeldLifetimeLock(t *testing.T) {
	tests := []struct {
		name        string
		releaseAt   time.Duration
		answersAt   time.Duration
		wantStarts  int32
		wantElapsed time.Duration
	}{
		// Redials are at 10, 30, 70, 150, 310, 630, 1130 ms.
		{name: "delays the start", releaseAt: time.Second, wantStarts: 1, wantElapsed: 1160 * time.Millisecond},
		{name: "daemon answers", answersAt: time.Second, wantElapsed: 1130 * time.Millisecond},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				var daemon scenario
				options := daemon.options(t)
				owner := hold(t, options.LockPath)
				if tt.releaseAt > 0 {
					time.AfterFunc(tt.releaseAt, func() {
						assert.Zero(t, daemon.starts.Load(), "started while the lock was held")
						assert.NoError(t, owner.Release())
					})
				}
				if tt.answersAt > 0 {
					time.AfterFunc(tt.answersAt, func() { daemon.up.Store(true) })
				}
				started := time.Now()

				got, err := Ensure(t.Context(), options)

				require.NoError(t, err)
				require.Equal(t, "conn", got)
				require.Equal(t, tt.wantStarts, daemon.starts.Load())
				require.Equal(t, tt.wantElapsed, time.Since(started))
			})
		})
	}
}

func TestEnsureBudget(t *testing.T) {
	tests := []struct {
		name        string
		held        bool
		backoff     Backoff
		wantElapsed time.Duration
		wantStarts  int32
	}{
		// The default delays are 10, 20, 40, 80, 160, 320, then 500 ms.
		{name: "lock held, defaults", held: true, wantElapsed: 5130 * time.Millisecond},
		{name: "start unanswered, defaults", wantElapsed: 5130 * time.Millisecond, wantStarts: 1},
		{name: "configured", backoff: Backoff{Initial: time.Second, Max: 3 * time.Second, Total: 10 * time.Second}, wantElapsed: 12 * time.Second, wantStarts: 1},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				var daemon scenario
				options := daemon.options(t)
				options.Backoff = tt.backoff
				options.Start = func(context.Context) error { daemon.starts.Add(1); return nil }
				if tt.held {
					hold(t, options.LockPath)
				}
				started := time.Now()

				_, err := Ensure(t.Context(), options)

				require.ErrorIs(t, err, ErrUnreachable)
				require.Equal(t, tt.held, errors.Is(err, ErrLockHeld))
				require.ErrorIs(t, err, fs.ErrNotExist)
				var pathErr *fs.PathError
				require.ErrorAs(t, err, &pathErr)
				if tt.held {
					require.EqualError(t, err, ErrLockHeld.Error()+" ("+ErrUnreachable.Error()+")")
				} else {
					require.EqualError(t, err, ErrUnreachable.Error()+": last dial: "+errRefused.Error())
				}
				require.Equal(t, tt.wantStarts, daemon.starts.Load())
				require.Equal(t, tt.wantElapsed, time.Since(started))
				require.NoDirExists(t, options.StartLockPath)
			})
		})
	}
}

func TestEnsureContextEndsTheWait(t *testing.T) {
	tests := []struct {
		name string
		held bool
		// blockFrom is the number of the first dial that returns only when the
		// context ends, past the budget; 0 means that none does.
		blockFrom int
	}{
		{name: "waiting for the lifetime lock", held: true},
		{name: "waiting for the started daemon"},
		{name: "dialing while the lifetime lock is held", held: true, blockFrom: 2},
		{name: "dialing the started daemon", blockFrom: 4},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				var daemon scenario
				options := daemon.options(t)
				options.Start = func(context.Context) error { return nil }
				if tt.blockFrom > 0 {
					options.Backoff.Total = 500 * time.Millisecond
					dials := 0
					options.Dial = func(ctx context.Context) (string, error) {
						if dials++; dials >= tt.blockFrom {
							<-ctx.Done()
						}
						return "", errRefused
					}
				}
				if tt.held {
					hold(t, options.LockPath)
				}
				ctx, cancel := context.WithTimeout(t.Context(), time.Second)
				defer cancel()
				started := time.Now()

				_, err := Ensure(ctx, options)

				require.ErrorIs(t, err, context.DeadlineExceeded)
				require.NotErrorIs(t, err, ErrUnreachable)
				require.Equal(t, time.Second, time.Since(started))
				require.NoDirExists(t, options.StartLockPath)
			})
		})
	}
}

// Start fails because the context ended, as a command that the context killed.
func TestEnsureCancelledStart(t *testing.T) {
	killed := errors.New("signal: killed")
	tests := []struct {
		name string
		// fail is what Start returns once the context has ended.
		fail    func(context.Context) error
		wantErr []error
		message string
	}{
		{
			name:    "error that does not say why",
			fail:    func(context.Context) error { return killed },
			wantErr: []error{context.Canceled, killed},
			message: "spawning daemon: context canceled: signal: killed",
		},
		{
			name:    "error that already matches the context",
			fail:    func(ctx context.Context) error { return ctx.Err() },
			wantErr: []error{context.Canceled},
			message: "spawning daemon: context canceled",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var daemon scenario
			options := daemon.options(t)
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			options.Start = func(ctx context.Context) error {
				cancel()
				return tt.fail(ctx)
			}

			_, err := Ensure(ctx, options)

			for _, want := range tt.wantErr {
				require.ErrorIs(t, err, want)
			}
			require.EqualError(t, err, tt.message)
			require.NoDirExists(t, options.StartLockPath)
		})
	}
}

func TestEnsureFailures(t *testing.T) {
	startFailed := errors.New("no such program")
	tests := []struct {
		name    string
		prepare func(t *testing.T, options *Options[string])
		wantErr string
	}{
		{
			name: "start fails", wantErr: "spawning daemon: no such program",
			prepare: func(_ *testing.T, options *Options[string]) {
				options.Start = func(context.Context) error { return startFailed }
			},
		},
		{
			name: "lifetime lock is unusable", wantErr: "is a directory",
			prepare: func(t *testing.T, options *Options[string]) {
				require.NoError(t, os.MkdirAll(options.LockPath, 0o700))
			},
		},
		{
			name: "missing dial", wantErr: "required",
			prepare: func(_ *testing.T, options *Options[string]) { options.Dial = nil },
		},
		{
			name: "missing start lock", wantErr: "required",
			prepare: func(_ *testing.T, options *Options[string]) { options.StartLockPath = "" },
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var daemon scenario
			options := daemon.options(t)
			tt.prepare(t, &options)

			_, err := Ensure(t.Context(), options)

			require.ErrorContains(t, err, tt.wantErr)
			require.Zero(t, daemon.starts.Load())
			require.NoDirExists(t, filepath.Join(filepath.Dir(options.LockPath), "start.lock"))
		})
	}
}

func TestEnsureClientsWaitForAnothersStart(t *testing.T) {
	tests := []struct {
		name    string
		prepare func(t *testing.T, options Options[string])
	}{
		{name: "lifetime lock held", prepare: func(t *testing.T, options Options[string]) { hold(t, options.LockPath) }},
		{name: "start lock held", prepare: func(t *testing.T, options Options[string]) { startLock(t, options, 0) }},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				var daemon scenario
				options := daemon.options(t)
				tt.prepare(t, options)
				time.AfterFunc(time.Second, func() { daemon.up.Store(true) })

				var clients sync.WaitGroup
				for range 8 {
					clients.Go(func() {
						got, err := Ensure(t.Context(), options)
						assert.NoError(t, err)
						assert.Equal(t, "conn", got)
					})
				}
				clients.Wait()

				require.Zero(t, daemon.starts.Load())
			})
		})
	}
}

// real I/O: goroutines race on the file system.
func TestStartLockHasOneWinner(t *testing.T) {
	path := filepath.Join(t.TempDir(), "runtime", "start.lock")
	const racers = 16
	start := make(chan struct{})
	releases := make(chan func(), racers)
	var wg sync.WaitGroup
	for range racers {
		wg.Go(func() {
			<-start
			release, acquired, err := acquireStartLock(path, time.Hour, slog.New(slog.DiscardHandler))
			assert.NoError(t, err)
			if acquired {
				releases <- release
			}
		})
	}
	close(start)
	wg.Wait()

	require.Len(t, releases, 1)
	(<-releases)()
	require.NoDirExists(t, path)
}

func TestRetryReturnsAnAttemptErrorBeforeTheDeadline(t *testing.T) {
	failed := errors.New("attempt failed")
	calls := 0
	err := retry(t.Context(), Backoff{}, func() (bool, error) {
		calls++
		return false, failed
	})
	require.ErrorIs(t, err, failed)
	require.Equal(t, 1, calls)
}
