package capture

import (
	"bnema.dev/go-wayland-bindings/client/extimagecapturesource"
	wlproto "bnema.dev/go-wayland-bindings/client/wayland"
	"bnema.dev/libnefer/wayland"
	"bnema.dev/libnefer/wayland/internal/owner"
)

// toplevelList is the part of ext_foreign_toplevel_list_v1 the Lister sends
// requests through. The generated binding proxy satisfies it.
type toplevelList interface {
	Stop() error
	Destroy() error
}

// ownerQueue runs requests on the connection's owner goroutine for events
// that arrive when no method of their object will be called again.
type ownerQueue interface {
	Post(task func())
}

// connQueue is the ownerQueue of a connection: its next Dispatch runs the task.
type connQueue struct{ c *wayland.Conn }

func (q connQueue) Post(task func()) { owner.Post(q.c, task) }

// outputSourceManager is the output source request surface used by capture.
type outputSourceManager interface {
	CreateSource(*wlproto.Output) (*extimagecapturesource.ExtImageCaptureSource, error)
	Destroy() error
}
