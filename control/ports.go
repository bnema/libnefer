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

// Stream yields the event lines of one subscription, one at a time.
// Next decodes the next line into *line: it first resets *line to
// EventLine{State: line.State[:0]} so State's capacity is reused; the
// bytes stay valid until the next call. Returning ctx.Err() unwrapped
// (identical value) promises the stream is intact: a partially read line
// is kept and the next call resumes it. Any other error is terminal.
// A line that is not a JSON object with a string "event" is ErrProtocol.
// Close may be called at any time, from any goroutine, more than once; it
// interrupts a Next in progress, which returns ErrClosed.
type Stream interface {
	Next(ctx context.Context, line *EventLine) error
	Close() error
}

// StreamDialer connects to socketPath, sends subscribe and reads the ack.
// A refusal is returned as the reply's *Error (ErrForbidden, ErrBusy,
// ErrBadRequest, …); a malformed ack is ErrProtocol. On any error the
// connection is closed.
type StreamDialer interface {
	DialStream(ctx context.Context, socketPath string) (Stream, error)
}
