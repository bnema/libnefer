package sse

import (
	"context"
	"fmt"
	"io"

	"bnema.dev/libnefer/ai"
)

// buffer is the capacity of the event channel.
const buffer = 16

// Handler turns SSE events into chat events.
type Handler struct {
	// Event handles one event. send delivers a chat event without loss and
	// reports false once ctx is done, in which case Event must return. done
	// marks the terminal event of a successful stream; a non-nil err ends the
	// stream with that error.
	Event func(ev Event, send func(ai.Event) bool) (done bool, err error)
	// Usage returns the usage to report on success, or nil when the provider
	// supplied none.
	Usage func() *ai.Usage
}

// Run reads body on its own goroutine and returns the chat event channel. The
// channel always ends with exactly one Done and is then closed; label prefixes
// the errors in it. Run owns body: it is closed when the stream ends and as
// soon as ctx is done.
//
// Delivery rules:
//   - ordinary events are never dropped: a send blocks until the consumer
//     reads or ctx is done;
//   - on success Usage (when supplied) then Done are sent the same way;
//   - only when ctx is done may queued events be evicted, to guarantee one
//     final Done{Err: ctx.Err()}.
//
// Consumers must read until the channel closes or cancel ctx.
func Run(ctx context.Context, label string, body io.ReadCloser, h Handler) <-chan ai.Event {
	out := make(chan ai.Event, buffer)
	go run(ctx, label, body, h, out)
	return out
}

func run(ctx context.Context, label string, body io.ReadCloser, h Handler, out chan ai.Event) {
	defer close(out)
	// Closing the body unblocks a read that ctx cannot otherwise interrupt.
	stop := context.AfterFunc(ctx, func() { _ = body.Close() })
	defer stop()
	defer body.Close()

	send := func(ev ai.Event) bool { return Send(ctx, out, ev) }
	var (
		done bool
		herr error
	)
	rerr := Read(body, func(ev Event) bool {
		if ctx.Err() != nil {
			return false
		}
		d, err := h.Event(ev, send)
		if ctx.Err() != nil {
			return false
		}
		if err != nil {
			herr = err
			return false
		}
		done = d
		return !d
	})

	switch {
	case ctx.Err() != nil:
		Finish(ctx, out, nil, nil)
	case herr != nil:
		Finish(ctx, out, nil, fmt.Errorf("%s: %w", label, herr))
	case rerr != nil:
		Finish(ctx, out, nil, fmt.Errorf("%s: read stream: %w", label, rerr))
	case !done:
		Finish(ctx, out, nil, fmt.Errorf("%s: stream ended early: %w", label, io.ErrUnexpectedEOF))
	default:
		var u *ai.Usage
		if h.Usage != nil {
			u = h.Usage()
		}
		Finish(ctx, out, u, nil)
	}
}

// Send delivers ev to out, blocking until the consumer reads it. It reports
// false, without sending, once ctx is done.
func Send(ctx context.Context, out chan<- ai.Event, ev ai.Event) bool {
	select {
	case out <- ev:
		return true
	case <-ctx.Done():
		return false
	}
}

// Finish ends the stream. When ctx is live it sends usage (if non-nil and err
// is nil) and then Done{Err: err}, each losslessly. When ctx is done, before
// or during those sends, it instead evicts queued events as needed to place
// exactly one Done{Err: ctx.Err()}. out must have a single producer.
func Finish(ctx context.Context, out chan ai.Event, usage *ai.Usage, err error) {
	if ctx.Err() == nil {
		if usage != nil && err == nil && !Send(ctx, out, *usage) {
			evict(ctx, out)
			return
		}
		if Send(ctx, out, ai.Done{Err: err}) {
			return
		}
	}
	evict(ctx, out)
}

// evict places Done{Err: ctx.Err()}, dropping the oldest queued event while
// the buffer is full.
func evict(ctx context.Context, out chan ai.Event) {
	done := ai.Done{Err: ctx.Err()}
	for {
		select {
		case out <- done:
			return
		default:
		}
		select {
		case <-out:
		default:
		}
	}
}
