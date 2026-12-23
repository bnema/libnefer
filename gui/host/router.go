package host

import (
	"slices"

	"bnema.dev/libnefer/wayland"
)

// Hosted is a surface the Router feeds; *Surface[T] implements it.
type Hosted interface {
	ID() wayland.SurfaceID
	Configure(w, h int32)
	Scale()
	FeedbackDone()
	Frame()
	FDReady(id uint64)
	Pointer(ev *wayland.PointerEvent)
	Key(ev *wayland.KeyEvent)
	KeyboardFocus(focused bool)
	ModifiersChanged(m wayland.Modifiers)
}

var _ Hosted = (*Surface[int])(nil)

// Router is a [wayland.Handler] that feeds hosted surfaces and forwards
// to the app's handler:
//   - Configure, Scale, FeedbackDone, Frame and KeyboardFocus reach the
//     matching surface, then always the app;
//   - Pointer and Key reach the matching surface, or the app when none
//     matches;
//   - ModifiersChanged reaches every surface, then the app;
//   - FDReady reaches the surface packed in the id's high 32 bits; ids with
//     zero high bits (raw app ids) reach the app;
//   - every other event reaches only the app.
//
// Surfaces live in a small slice found by a linear scan: no event allocates.
type Router struct {
	app    wayland.Handler
	hosted []Hosted
}

// NewRouter returns a Router that forwards to app.
func NewRouter(app wayland.Handler) *Router { return &Router{app: app} }

// Add hosts h. A surface with the same ID is replaced.
func (r *Router) Add(h Hosted) {
	for i, o := range r.hosted {
		if o.ID() == h.ID() {
			r.hosted[i] = h
			return
		}
	}
	r.hosted = append(r.hosted, h)
}

// Remove stops hosting the surface id. It does not touch the surface: its
// release-fd watches stay registered until [Surface.Close] removes them, so
// close the surface before or together with Remove.
func (r *Router) Remove(id wayland.SurfaceID) {
	for i, o := range r.hosted {
		if o.ID() == id {
			r.hosted = slices.Delete(r.hosted, i, i+1) // clears the freed slot
			return
		}
	}
}

func (r *Router) find(id wayland.SurfaceID) Hosted {
	for _, h := range r.hosted {
		if h.ID() == id {
			return h
		}
	}
	return nil
}

func (r *Router) OutputAdded(out *wayland.Output) { r.app.OutputAdded(out) }
func (r *Router) OutputRemoved(global uint32)     { r.app.OutputRemoved(global) }
func (r *Router) Error(err error)                 { r.app.Error(err) }
func (r *Router) Closed(id wayland.SurfaceID)     { r.app.Closed(id) }
func (r *Router) PopupDone(id wayland.SurfaceID)  { r.app.PopupDone(id) }
func (r *Router) Locked()                         { r.app.Locked() }
func (r *Router) LockFinished()                   { r.app.LockFinished() }
func (r *Router) SecretChanged(count int)         { r.app.SecretChanged(count) }

func (r *Router) Configure(id wayland.SurfaceID, w, h int32) {
	if s := r.find(id); s != nil {
		s.Configure(w, h)
	}
	r.app.Configure(id, w, h)
}

func (r *Router) Scale(id wayland.SurfaceID, scale float64) {
	if s := r.find(id); s != nil {
		s.Scale()
	}
	r.app.Scale(id, scale)
}

func (r *Router) FeedbackDone(id wayland.SurfaceID) {
	if s := r.find(id); s != nil {
		s.FeedbackDone()
	}
	r.app.FeedbackDone(id)
}

func (r *Router) Frame(id wayland.SurfaceID) {
	if s := r.find(id); s != nil {
		s.Frame()
	}
	r.app.Frame(id)
}

func (r *Router) KeyboardFocus(id wayland.SurfaceID, focused bool) {
	if s := r.find(id); s != nil {
		s.KeyboardFocus(focused)
	}
	r.app.KeyboardFocus(id, focused)
}

func (r *Router) Pointer(ev *wayland.PointerEvent) {
	if s := r.find(ev.Surface); s != nil {
		s.Pointer(ev)
		return
	}
	r.app.Pointer(ev)
}

func (r *Router) Key(ev *wayland.KeyEvent) {
	if s := r.find(ev.Surface); s != nil {
		s.Key(ev)
		return
	}
	r.app.Key(ev)
}

func (r *Router) ModifiersChanged(m wayland.Modifiers) {
	for _, s := range r.hosted {
		s.ModifiersChanged(m)
	}
	r.app.ModifiersChanged(m)
}

// FDReady routes an id with non-zero high bits to the hosted surface they
// name, and drops it when no hosted surface matches. Ids with zero high bits
// are the app's own watches and reach the app, so app ids must fit in 32
// bits.
func (r *Router) FDReady(id uint64) {
	if id>>32 == 0 {
		r.app.FDReady(id)
		return
	}
	if s := r.find(wayland.SurfaceID(id >> 32)); s != nil {
		s.FDReady(id)
	}
}

var _ wayland.Handler = (*Router)(nil)
