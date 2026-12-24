//go:build unix

// Command headless-editor starts an isolated NeferWL session, types a marker
// into nvim, saves it and writes a screenshot of the editor.
package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"time"

	"bnema.dev/libnefer/internal/headless"
	"bnema.dev/libnefer/session"
)

func main() { os.Exit(run()) }

func run() (code int) {
	bin := flag.String("bin", "", "neferwl binary (default $NEFERWL_BIN or PATH)")
	out := flag.String("out", "./headless-editor.png", "PNG output path")
	marker := flag.String("marker", "hello from libnefer", "text typed into the editor")
	flag.Parse()

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	ctx, cancel := context.WithTimeout(ctx, 90*time.Second)
	defer cancel()

	s, err := session.Start(ctx, session.Options{Bin: *bin})
	if err != nil {
		fmt.Fprintln(os.Stderr, "start:", err)
		return 1
	}
	defer func() {
		if err := s.Close(); err != nil {
			fmt.Fprintln(os.Stderr, "close:", err)
			code = 1
		}
	}()

	c, err := s.Dial(ctx)
	if err != nil {
		fmt.Fprintln(os.Stderr, "dial:", err)
		return 1
	}
	defer c.Close()

	p, err := headless.RunProof(ctx, c, s, *marker)
	if err != nil {
		fmt.Fprintln(os.Stderr, "proof:", err)
		return 1
	}
	if err := os.WriteFile(*out, p.Shot, 0o644); err != nil {
		fmt.Fprintln(os.Stderr, "write png:", err)
		return 1
	}
	line, _ := json.Marshal(map[string]any{
		"session":          s.ID,
		"saved":            p.Saved,
		"colours":          p.Colours,
		"baseline_colours": p.BaselineColours,
		"png":              *out,
	})
	fmt.Println(string(line))
	// RunProof has already verified the saved text.
	if p.Colours < headless.MinColours || p.Colours <= p.BaselineColours {
		fmt.Fprintln(os.Stderr, "proof failed: unexpected colour counts")
		return 1
	}
	return 0
}
