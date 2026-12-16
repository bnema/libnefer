package control

import "context"

// Transport carries one request at a time to a NeferWL session and returns
// the matching reply. Implementations assign request IDs and must return
// ErrProtocol (wrapped) for a malformed or mismatched reply. After any
// error the Transport is not reused.
type Transport interface {
	RoundTrip(ctx context.Context, req Request) (Reply, error)
	Close() error
}

// Dialer opens a Transport to the control socket at socketPath.
type Dialer interface {
	Dial(ctx context.Context, socketPath string) (Transport, error)
}
