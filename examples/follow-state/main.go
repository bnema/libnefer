//go:build unix

// Command follow-state prints the state events of a NeferWL session until it
// is interrupted.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"slices"

	"bnema.dev/libnefer/control"
	"bnema.dev/libnefer/control/unixsock"
)

func main() { os.Exit(run()) }

func run() int {
	session := flag.String("session", "", "session id (required)")
	runtimeDir := flag.String("runtime-dir", "", "runtime directory (default $XDG_RUNTIME_DIR)")
	flag.Parse()
	if *session == "" {
		fmt.Fprintln(os.Stderr, "follow-state: -session is required")
		flag.Usage()
		return 2
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()

	var opts []control.Option
	if *runtimeDir != "" {
		opts = append(opts, control.WithRuntimeDir(*runtimeDir))
	}
	// The hello reply says whether the server sends input events.
	c, err := unixsock.Dial(ctx, *session, opts...)
	if err != nil {
		fmt.Fprintln(os.Stderr, "dial:", err)
		return 1
	}
	inputEvents := slices.Contains(c.Hello().Events, "input")
	_ = c.Close()
	if !inputEvents {
		fmt.Println("server sends no input events")
	}

	sub, err := unixsock.Subscribe(ctx, *session, opts...)
	if err != nil {
		fmt.Fprintln(os.Stderr, "subscribe:", err)
		return 1
	}
	defer sub.Close()

	for {
		ev, err := sub.Next(ctx)
		switch {
		case ctx.Err() != nil:
			return 0 // interrupted
		case errors.Is(err, control.ErrClosed):
			return 0
		case err != nil:
			fmt.Fprintln(os.Stderr, "error:", err)
			return 1
		}
		switch ev.Kind {
		case control.EventReset:
			fmt.Printf("reset rev=%d windows=%d\n", ev.Rev, len(ev.State.Windows))
		case control.EventState:
			fmt.Printf("state rev=%d prev=%d changed=%s skipped=%d\n", ev.Rev, ev.Prev, ev.Changed, ev.Skipped())
		case control.EventLocked:
			fmt.Println("locked: state is stale")
		case control.EventInput:
			if inputEvents {
				fmt.Println("input: user activity")
			}
		case control.EventDisconnected:
			fmt.Printf("disconnected: %v; reconnecting\n", ev.Err)
		case control.EventEnd:
			fmt.Printf("end: %v\n", ev.Err)
			return 1
		}
	}
}
