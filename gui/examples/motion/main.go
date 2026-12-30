// Command motion shows the animations of gui: pick effects, which combine, and
// tune how they run with the sliders. Slow motion shows the details.
package main

import (
	"context"
	_ "embed"
	"errors"
	"fmt"
	"os"
	"os/signal"
	"syscall"

	"bnema.dev/libnefer/gui"
	"bnema.dev/libnefer/gui/host"
	"bnema.dev/libnefer/wayland"
)

//go:embed app.css
var stylesheet string

type window struct {
	wayland.NopHandler
	done bool
	err  error
}

func (w *window) Closed(wayland.SurfaceID) { w.done = true }
func (w *window) Error(err error)          { w.err = errors.Join(w.err, err) }

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := run(ctx); err != nil {
		fmt.Fprintln(os.Stderr, "motion:", err)
		os.Exit(1)
	}
}

func run(ctx context.Context) (err error) {
	conn, err := wayland.Connect(ctx, "")
	if err != nil {
		return fmt.Errorf("connect: %w", err)
	}
	var s *host.Surface[Model]
	defer func() {
		err = errors.Join(err, conn.Close())
		if s != nil {
			err = errors.Join(err, s.CloseAfterConn())
		}
	}()
	surf, err := conn.NewToplevel("Motion", 1180, 760)
	if err != nil {
		return fmt.Errorf("window: %w", err)
	}
	m := NewModel()
	s = host.NewSurface(conn, surf, host.Config{Renderer: gui.RendererConfig{Motion: m.motion()}}, m, view)
	if err := s.SetStyles(stylesheet); err != nil {
		return err
	}
	w := &window{}
	router := host.NewRouter(w)
	router.Add(s)
	for !w.done {
		select {
		case <-ctx.Done():
			return nil
		case <-conn.Wake():
			if err := conn.Dispatch(router); err != nil {
				return fmt.Errorf("dispatch: %w", err)
			}
		case <-s.Wake():
		case <-s.Timer():
		}
		if w.err != nil {
			return w.err
		}
		if err := s.Draw(); err != nil {
			return err
		}
		if m.changed {
			m.changed = false
			s.SetMotion(m.motion())
		}
	}
	return nil
}
