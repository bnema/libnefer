package main

import (
	"testing"
	"testing/synctest"
	"time"

	"bnema.dev/libnefer/gui"
	"bnema.dev/libnefer/gui/guitest"
	"bnema.dev/libnefer/gui/motion"
)

// Every page is laid out, moves and comes to rest.
func TestPages(t *testing.T) {
	for _, p := range pages {
		synctest.Test(t, func(t *testing.T) {
			m := NewModel()
			r, err := guitest.NewRenderer(gui.RendererConfig{Motion: m.motion()})
			if err != nil {
				t.Fatal(err)
			}
			defer r.Close()
			if err := r.SetStyles(stylesheet); err != nil {
				t.Fatal(err)
			}
			r.Resize(1180, 760, 1)
			rest := func() {
				t.Helper()
				r.Invalidate()
				for range 600 {
					var out gui.Output
					ok, err := r.Render(&out, m, view)
					if err != nil {
						t.Fatal(err)
					}
					if !ok {
						return
					}
					time.Sleep(16 * time.Millisecond)
				}
				t.Fatalf("%s never rests", p.key)
			}
			rest()
			m.changed = false
			r.Invalidate()
			rest()
			if m.changed {
				t.Fatal("a frame without input changes the settings: the window never rests")
			}
			m.Page = p.key
			rest()
			m.Shown, m.Knob, m.Opened, m.Dialog = false, true, "red", true
			m.shuffle()
			m.add()
			rest()
			m.Dialog, m.Opened = false, ""
			rest()
		})
	}
}

func TestCatalogue(t *testing.T) {
	m := NewModel()
	for _, e := range catalogue {
		if l := e.make(m)(1, motion.Box{W: 100, H: 50}); l.Opacity != 1 || l.X != 0 || l.Y != 0 || l.ScaleX != 1 || l.ScaleY != 1 || l.Blur != 0 || l.Cut != (motion.Cut{}) {
			t.Errorf("%s does not end in the natural look: %+v", e.name, l)
		}
	}
}
