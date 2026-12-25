//go:build linux || darwin

package daemon

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"time"

	"bnema.dev/libnefer/mux/safedir"
)

var (
	// ErrUnreachable reports that the daemon did not answer within the budget.
	ErrUnreachable = errors.New("daemon did not become reachable")
	// ErrLockHeld reports that the lifetime lock stayed held for the whole
	// budget while the daemon never answered, for example a daemon of an older
	// program with another endpoint. Starting another one cannot help. An error
	// that is ErrLockHeld is also ErrUnreachable: test for ErrLockHeld first.
	ErrLockHeld = errors.New("a daemon holds the lifetime lock but did not answer within the start budget")
)

const (
	defaultInitial    = 10 * time.Millisecond
	defaultMax        = 500 * time.Millisecond
	defaultTotal      = 5 * time.Second
	defaultStaleAfter = 10 * time.Second
)

// Backoff times the redials of Ensure: the delay starts at Initial and doubles
// up to Max, until Total has passed. A field that is not positive takes its
// default.
type Backoff struct {
	Initial time.Duration // default 10 ms
	Max     time.Duration // default 500 ms
	Total   time.Duration // default 5 s
}

func (b Backoff) withDefaults() Backoff {
	if b.Initial <= 0 {
		b.Initial = defaultInitial
	}
	if b.Max <= 0 {
		b.Max = defaultMax
	}
	if b.Total <= 0 {
		b.Total = defaultTotal
	}
	return b
}

// Options tells Ensure how to reach and start a daemon. LockPath,
// StartLockPath, Dial and Start are required.
type Options[T any] struct {
	// LockPath is the file of the lifetime lock the daemon holds.
	LockPath string
	// StartLockPath is the directory that exists while one client starts the
	// daemon. Its parent is created private, or must already be so.
	StartLockPath string
	// StaleAfter is the age after which a start lock is taken to be abandoned
	// and is taken over. Not positive means 10 s. Keep it longer than a start
	// and Backoff.Total together.
	StaleAfter time.Duration
	Backoff    Backoff
	// Dial connects to the daemon. Any error means it did not answer. It must
	// return when ctx ends: Ensure does not interrupt it, even past the budget.
	Dial func(ctx context.Context) (T, error)
	// Start starts the daemon. It need not wait until the daemon answers.
	Start func(ctx context.Context) error
	// Log receives the progress of a start. Nil means no logs.
	Log *slog.Logger
}

// Ensure returns what Dial returns for a running daemon, starting one if needed.
//
// It dials once. If that fails, it redials until the daemon answers or the
// lifetime lock is free, so that it never starts a daemon while another one is
// starting up or shutting down. Then the client that creates the start lock
// calls Start, and every client redials until the daemon answers. Each of those
// two waits has the whole Backoff.Total.
//
// The start lock does not make a single start certain. A client that dialed just
// before the daemon answered can create the lock just after its owner removed
// it, and two clients that find the same stale lock can both take it over. The
// lifetime lock still lets only one daemon run at a time.
//
// The returned error is ErrUnreachable or ErrLockHeld when a budget runs out,
// and then also matches the last error of Dial. It is that of ctx when ctx ends;
// if Start failed by then, it matches the error of Start too.
func Ensure[T any](ctx context.Context, options Options[T]) (T, error) {
	var zero T
	if options.LockPath == "" || options.StartLockPath == "" || options.Dial == nil || options.Start == nil {
		return zero, errors.New("daemon: LockPath, StartLockPath, Dial and Start are required")
	}
	options.Backoff = options.Backoff.withDefaults()
	if options.StaleAfter <= 0 {
		options.StaleAfter = defaultStaleAfter
	}
	if options.Log == nil {
		options.Log = slog.New(slog.DiscardHandler)
	}

	if err := ctx.Err(); err != nil {
		return zero, err
	}
	if target, err := options.Dial(ctx); err == nil {
		return target, nil
	}
	target, answered, err := waitForTargetOrLock(ctx, options)
	if err != nil {
		return zero, err
	}
	if answered {
		return target, nil
	}
	return startAndDial(ctx, options)
}

// waitForTargetOrLock dials and probes the lifetime lock until the daemon
// answers (answered is true) or the lock is free.
func waitForTargetOrLock[T any](ctx context.Context, options Options[T]) (target T, answered bool, err error) {
	var zero T
	var lastDialErr error
	err = retry(ctx, options.Backoff, func() (bool, error) {
		dialed, dialErr := options.Dial(ctx)
		if dialErr == nil {
			target, answered = dialed, true
			return true, nil
		}
		lastDialErr = dialErr
		owner, lockErr := TryAcquire(options.LockPath)
		if errors.Is(lockErr, ErrBusy) {
			return false, nil
		}
		if lockErr != nil {
			return false, lockErr
		}
		// The lock was only probed: the daemon to start must be able to take it.
		if err := owner.Release(); err != nil {
			return false, fmt.Errorf("release lifetime lock probe: %w", err)
		}
		return true, nil
	})
	if errors.Is(err, ErrUnreachable) {
		// The budget only runs out on a held lock.
		err = lockHeldError{lastDial: lastDialErr}
	}
	if err != nil {
		return zero, false, err
	}
	return target, answered, nil
}

// lockHeldError matches the last dial error without putting it in the message.
type lockHeldError struct{ lastDial error }

func (e lockHeldError) Error() string {
	return fmt.Sprintf("%v (%v)", ErrLockHeld, ErrUnreachable)
}

func (e lockHeldError) Unwrap() []error {
	return []error{ErrLockHeld, ErrUnreachable, e.lastDial}
}

// startAndDial dials once more, starts the daemon if this caller creates the
// start lock, and redials until the daemon answers.
func startAndDial[T any](ctx context.Context, options Options[T]) (T, error) {
	var zero T
	log := options.Log
	if err := ctx.Err(); err != nil {
		return zero, err
	}
	if target, err := options.Dial(ctx); err == nil {
		log.Debug("daemon already reachable", "start_lock", options.StartLockPath)
		return target, nil
	}

	release, acquired, err := acquireStartLock(options.StartLockPath, options.StaleAfter, log)
	if err != nil {
		return zero, fmt.Errorf("acquiring spawn lock: %w", err)
	}
	if acquired {
		// Hold the lock until the daemon answers (or the start fails), so that
		// late clients keep waiting rather than starting a second daemon.
		defer release()
		log.Info("spawning daemon", "start_lock", options.StartLockPath)
		if err := ctx.Err(); err != nil {
			return zero, err
		}
		if err := options.Start(ctx); err != nil {
			// The end of ctx can be what made Start fail, in words that do not
			// say so, such as "signal: killed".
			if ctxErr := ctx.Err(); ctxErr != nil && !errors.Is(err, ctxErr) {
				err = fmt.Errorf("%w: %w", ctxErr, err)
			}
			log.Error("daemon spawn failed", "err", err)
			return zero, fmt.Errorf("spawning daemon: %w", err)
		}
	} else {
		log.Debug("waiting for daemon spawned by another process", "start_lock", options.StartLockPath)
	}

	var target T
	var lastDialErr error
	err = retry(ctx, options.Backoff, func() (bool, error) {
		dialed, dialErr := options.Dial(ctx)
		if dialErr != nil {
			lastDialErr = dialErr
			return false, nil
		}
		target = dialed
		return true, nil
	})
	if errors.Is(err, ErrUnreachable) {
		log.Error("daemon did not become reachable before retry budget expired", "start_lock", options.StartLockPath, "budget", options.Backoff.Total, "last_dial_error", lastDialErr)
		err = fmt.Errorf("%w: last dial: %w", ErrUnreachable, lastDialErr)
	}
	if err != nil {
		return zero, err
	}
	return target, nil
}

// acquireStartLock attempts to create the start lock directory. It returns
// acquired=true with a release closure when it wins, acquired=false (with a
// no-op release) when another process holds a fresh lock, and takes over a lock
// older than staleAfter.
func acquireStartLock(path string, staleAfter time.Duration, log *slog.Logger) (release func(), acquired bool, err error) {
	if err := safedir.EnsurePrivate(filepath.Dir(path)); err != nil {
		return nil, false, err
	}
	release = func() { _ = os.Remove(path) }

	if mkErr := os.Mkdir(path, 0o700); mkErr == nil {
		return release, true, nil
	} else if !errors.Is(mkErr, os.ErrExist) {
		return nil, false, mkErr
	}

	// Lock exists: take it over only if it looks abandoned.
	if info, statErr := os.Stat(path); statErr == nil && time.Since(info.ModTime()) > staleAfter {
		log.Warn("taking over stale daemon spawn lock", "path", path, "age", time.Since(info.ModTime()))
		_ = os.Remove(path)
		if mkErr := os.Mkdir(path, 0o700); mkErr == nil {
			return release, true, nil
		}
	}

	// A live peer is starting the daemon; wait for it by redialing.
	return func() {}, false, nil
}

// retry calls attempt until it reports that it is done or fails, waiting as
// backoff says. It returns ErrUnreachable when the total budget runs out.
func retry(ctx context.Context, backoff Backoff, attempt func() (done bool, err error)) error {
	deadline := time.Now().Add(backoff.Total)
	delay := backoff.Initial
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		done, err := attempt()
		if err != nil || done {
			return err
		}
		// The end of ctx can be what made the attempt fail: it is reported
		// rather than the end of the budget.
		if err := ctx.Err(); err != nil {
			return err
		}
		if !time.Now().Before(deadline) {
			return ErrUnreachable
		}
		if err := wait(ctx, delay); err != nil {
			return err
		}
		if delay *= 2; delay > backoff.Max {
			delay = backoff.Max
		}
	}
}

func wait(ctx context.Context, delay time.Duration) error {
	timer := time.NewTimer(delay)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}
