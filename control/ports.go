package control

import "context"

// Transport carries one request at a time to a NeferWL session and returns
// the matching reply. Implementations assign request IDs and must return
// ErrProtocol (wrapped) for a malformed or mismatched reply. After any
// error the Transport is not reused.
//
// Close may be called at any time, from any goroutine, and more than once. It
// must not wait for a RoundTrip in progress: it interrupts that call's I/O so
// it returns promptly with an error (ErrClosed). A RoundTrip started after
// Close returns ErrClosed. RoundTrip honors ctx while waiting for its turn:
// a call whose context ends before it started returns ctx.Err() without
// sending anything and without closing the Transport.
type Transport interface {
	RoundTrip(ctx context.Context, req Request) (Reply, error)
	Close() error
}

// Dialer opens a Transport to the control socket at socketPath.
type Dialer interface {
	Dial(ctx context.Context, socketPath string) (Transport, error)
}
