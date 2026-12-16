package control

import "context"

// Transport carries one request at a time to a NeferWL session and returns
// the matching reply. Implementations assign request IDs and must return
// ErrProtocol (wrapped) for a malformed or mismatched reply.
//
// Returning ctx.Err() unwrapped (the identical value) promises that no byte
// of the request was written; the Transport stays usable. Any other error is
// terminal and the Transport is not reused. After a partial or complete
// write, wrap the context error.
//
// Close may be called at any time, from any goroutine, and more than once. It
// must not wait for a RoundTrip in progress: it interrupts that call's I/O so
// it returns promptly with an error (ErrClosed). A RoundTrip started after
// Close returns ErrClosed. RoundTrip honors ctx while waiting for its turn.
type Transport interface {
	RoundTrip(ctx context.Context, req Request) (Reply, error)
	Close() error
}

// Dialer opens a Transport to the control socket at socketPath.
type Dialer interface {
	Dial(ctx context.Context, socketPath string) (Transport, error)
}
