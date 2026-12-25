//go:build linux || darwin

package daemon_test

import (
	"context"
	"fmt"
	"log"
	"net"
	"os"
	"path/filepath"
	"time"

	"bnema.dev/libnefer/mux/daemon"
	"bnema.dev/libnefer/mux/unixsock"
)

// The daemon runs here in a goroutine, so that the example is one program. A
// real Start runs a launcher instead: see the package comment.
func Example() {
	// A short path: that of a Unix socket is limited.
	dir, err := os.MkdirTemp("/tmp", "app")
	if err != nil {
		log.Fatal(err)
	}
	defer os.RemoveAll(dir)
	lockPath := filepath.Join(dir, "lifetime.lock")
	socket := filepath.Join(dir, "daemon.sock")

	ctx, cancel := context.WithCancel(context.Background())
	stopped := make(chan error, 1)

	// The daemon runs until ctx ends.
	serve := func(listening chan<- error) error {
		// A timeout of its own: a daemon that does not get the lock must exit.
		lockCtx, cancelLock := context.WithTimeout(ctx, time.Second)
		owner, err := daemon.Acquire(lockCtx, lockPath, 25*time.Millisecond)
		cancelLock()
		if err != nil {
			listening <- err
			return err
		}
		defer owner.Release()

		// Under the lifetime lock. Bind removes the socket file that a killed
		// daemon left, which would make net.Listen fail.
		listener, err := unixsock.Bind(socket)
		listening <- err
		if err != nil {
			return err
		}
		defer listener.Close()
		<-ctx.Done()
		return nil
	}

	conn, err := daemon.Ensure(ctx, daemon.Options[net.Conn]{
		LockPath:      lockPath,
		StartLockPath: filepath.Join(dir, "start.lock"),
		Dial: func(ctx context.Context) (net.Conn, error) {
			var dialer net.Dialer
			return dialer.DialContext(ctx, "unix", socket)
		},
		Start: func(context.Context) error {
			listening := make(chan error, 1)
			go func() { stopped <- serve(listening) }()
			return <-listening
		},
	})
	if err != nil {
		log.Fatal(err)
	}
	conn.Close()
	fmt.Println("connected")

	cancel()
	if err := <-stopped; err != nil {
		log.Fatal(err)
	}
	// Output: connected
}
