// Package daemon is what a program needs to run one background process per
// user and reach it.
//
// The daemon holds a lifetime lock, taken with Acquire, for as long as it runs.
// A client calls Ensure, which dials the daemon and, when it does not answer and
// nothing holds the lifetime lock, lets one client start it while the others
// redial. The start itself is made of two halves: the client calls RunLauncher
// to run a short-lived launcher, and the launcher calls StartDetached to start
// the daemon in a new session, so that the daemon does not descend from the
// client. The context of RunLauncher bounds a launcher that hangs.
//
// The daemon takes its lock with Acquire, not TryAcquire: a client that looks
// whether the lock is free holds it for a moment. Give Acquire a short timeout of
// its own, not the context the daemon runs with: a daemon that does not get the
// lock must exit. Two starts are possible (see Ensure), and with the run context
// the second daemon would wait for ever, trying again and again, and would take
// over when the first one stops.
//
//	// Daemon.
//	lockCtx, cancel := context.WithTimeout(ctx, time.Second)
//	owner, err := daemon.Acquire(lockCtx, lockPath, 25*time.Millisecond)
//	cancel()
//	if err != nil {
//		return err // another daemon runs: exit
//	}
//	defer owner.Release()
//
//	// Client.
//	conn, err := daemon.Ensure(ctx, daemon.Options[net.Conn]{
//		LockPath:      lockPath,
//		StartLockPath: startLockPath,
//		Dial:          dial,
//		Start: func(ctx context.Context) error {
//			return daemon.RunLauncher(ctx, daemon.Command{Path: executable, Args: []string{"launch"}})
//		},
//	})
//
//	// The "launch" command of the program.
//	return daemon.StartDetached(daemon.Command{Path: executable, Args: []string{"serve"}})
//
// Concurrency: the functions and methods are safe for concurrent use. The
// lifetime lock is an advisory flock, so it excludes other processes and other
// Owners of the same process. The start lock is weaker: see Ensure.
//
// Durability: nothing here is meant to survive a reboot, and nothing is synced.
// The kernel releases the lifetime lock when its process ends, while the lock
// file stays. The start lock of a process that died stays until it is stale.
//
// The package supports Linux and macOS.
package daemon
