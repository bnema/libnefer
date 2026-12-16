package control

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"time"
)

// EventKind identifies what an Event reports.
type EventKind uint8

// Event kinds.
const (
	// EventReset carries a full state; earlier incremental knowledge is void.
	EventReset EventKind = iota + 1
	// EventState carries a new state following the previous state event.
	EventState
	// EventLocked means the desktop is locked; the state is stale until the
	// next EventReset.
	EventLocked
	// EventEnd means the server ended the subscription; it is terminal.
	EventEnd
	// EventDisconnected means the stream was lost; the next call reconnects.
	EventDisconnected
)

func (k EventKind) String() string {
	switch k {
	case EventReset:
		return "reset"
	case EventState:
		return "state"
	case EventLocked:
		return "locked"
	case EventEnd:
		return "end"
	case EventDisconnected:
		return "disconnected"
	}
	return "unknown"
}

// Event is one observation of a Subscription.
type Event struct {
	Kind    EventKind
	Rev     uint64  // EventReset, EventState
	Prev    uint64  // EventState
	Changed Changes // EventState: relative to the previous state event
	State   State   // EventReset, EventState; read-only, shared with Current
	// Restarted is set on EventReset when Rev is below the last rev seen, so
	// earlier revs are void. It is best effort: the wire carries no session
	// epoch, so any reset that follows EventDisconnected voids earlier revs.
	Restarted bool
	Err       error // EventEnd: the server's *Error; EventDisconnected: the cause
}

// Skipped returns how many revisions an EventState coalesced, 0 otherwise.
func (e Event) Skipped() uint64 {
	if e.Kind == EventState && e.Rev > e.Prev+1 {
		return e.Rev - e.Prev - 1
	}
	return 0
}

const (
	defaultBackoffInitial  = 100 * time.Millisecond
	defaultBackoffMax      = 5 * time.Second
	defaultBackoffAttempts = 10
)

// WithBackoff sets the reconnection schedule of a Subscription: it waits
// initial before the first attempt, doubling up to max; after attempts
// consecutive attempts without a confirmed connection, Next returns
// ErrReconnect. attempts 0 disables reconnection. Dial ignores it. Defaults:
// 100ms, 5s, 10.
func WithBackoff(initial, max time.Duration, attempts int) Option {
	return func(c *dialConfig) {
		c.backoffInitial, c.backoffMax, c.backoffAttempts, c.backoffSet = initial, max, attempts, true
	}
}

// Subscription follows the state stream of a session. Next, WaitRev and
// Current must be called from one goroutine at a time; Close may be called
// from any goroutine.
type Subscription struct {
	d          StreamDialer
	runtimeDir string
	sid        SessionID

	initial, max time.Duration
	attempts     int

	mu      sync.Mutex
	st      Stream // nil when lost; written only by Next, under mu
	line    EventLine
	last    Event
	haveRev bool
	fresh   bool
	locked  bool
	attempt int
	lastErr error
	term    error
	closed  atomic.Bool

	base       context.Context
	baseCancel context.CancelFunc
	once       sync.Once
	closeErr   error
}

// Subscribe opens the state stream of session id. The first dial is not
// retried: its error is returned unchanged.
func Subscribe(ctx context.Context, d StreamDialer, id string, opts ...Option) (*Subscription, error) {
	cfg, sid, err := resolveSession(id, opts)
	if err != nil {
		return nil, err
	}
	initial, max, attempts := defaultBackoffInitial, defaultBackoffMax, defaultBackoffAttempts
	if cfg.backoffSet {
		if cfg.backoffInitial <= 0 || cfg.backoffMax < cfg.backoffInitial || cfg.backoffAttempts < 0 {
			return nil, fmt.Errorf("%w: invalid backoff", ErrInvalidArgument)
		}
		initial, max, attempts = cfg.backoffInitial, cfg.backoffMax, cfg.backoffAttempts
	}
	path, err := checkSessionPath(cfg.runtimeDir, sid)
	if err != nil {
		return nil, err
	}
	st, err := d.DialStream(ctx, path)
	if err != nil {
		return nil, err
	}
	s := &Subscription{
		d: d, runtimeDir: cfg.runtimeDir, sid: sid,
		initial: initial, max: max, attempts: attempts, st: st,
	}
	s.base, s.baseCancel = context.WithCancel(context.Background())
	return s, nil
}

// Next returns the next event. A cancelled ctx returns ctx.Err() and leaves
// the subscription usable. After EventDisconnected the next call reconnects
// with bounded backoff; any reset after a disconnect voids earlier revs.
func (s *Subscription) Next(ctx context.Context) (Event, error) {
	for {
		if s.closed.Load() {
			return Event{}, ErrClosed
		}
		if s.term != nil {
			return Event{}, s.term
		}
		if s.st == nil {
			if err := s.reconnect(ctx); err != nil {
				return Event{}, err
			}
			continue
		}
		err := s.st.Next(ctx, &s.line)
		if err != nil {
			if cerr := ctx.Err(); cerr != nil && err == cerr {
				return Event{}, err
			}
			if s.closed.Load() {
				return Event{}, ErrClosed
			}
			return s.lose(err), nil
		}
		if ev, ok := s.handle(); ok {
			return ev, nil
		}
	}
}

// closeStream closes and drops the current stream.
func (s *Subscription) closeStream() {
	s.mu.Lock()
	if s.st != nil {
		_ = s.st.Close()
		s.st = nil
	}
	s.mu.Unlock()
}

// lose drops the stream and reports the loss.
func (s *Subscription) lose(err error) Event {
	s.closeStream()
	s.fresh, s.locked = false, false
	s.lastErr = err
	return Event{Kind: EventDisconnected, Err: err}
}

func protocolErr(format string, a ...any) error {
	return fmt.Errorf("%w: "+format, append([]any{ErrProtocol}, a...)...)
}

// handle interprets s.line. It reports false when the line is skipped.
func (s *Subscription) handle() (Event, bool) {
	l := &s.line
	switch l.Event {
	case "state":
		if l.Reset {
			if l.Rev == 0 {
				return s.lose(protocolErr("zero rev")), true
			}
			if len(l.State) == 0 {
				return s.lose(protocolErr("state line without state")), true
			}
			var st State
			if err := json.Unmarshal(l.State, &st); err != nil {
				return s.lose(protocolErr("decode state: %v", err)), true
			}
			ev := Event{Kind: EventReset, Rev: l.Rev, State: st,
				Restarted: s.haveRev && l.Rev < s.last.Rev}
			s.last, s.haveRev, s.fresh, s.locked = ev, true, true, false
			return ev, true
		}
		switch {
		case !s.fresh:
			return s.lose(protocolErr("state line before reset")), true
		case l.Prev != s.last.Rev:
			return s.lose(protocolErr("prev %d, last rev %d", l.Prev, s.last.Rev)), true
		case l.Rev <= l.Prev:
			return s.lose(protocolErr("rev %d not above prev %d", l.Rev, l.Prev)), true
		case len(l.State) == 0:
			return s.lose(protocolErr("state line without state")), true
		}
		var st State
		if err := json.Unmarshal(l.State, &st); err != nil {
			return s.lose(protocolErr("decode state: %v", err)), true
		}
		ev := Event{Kind: EventState, Rev: l.Rev, Prev: l.Prev, Changed: l.Changed, State: st}
		s.last = ev
		s.attempt = 0 // a reset followed by a valid line confirms the connection
		return ev, true
	case "locked":
		if s.locked {
			return Event{}, false
		}
		if s.fresh {
			s.attempt = 0
		}
		s.locked, s.fresh = true, false
		return Event{Kind: EventLocked}, true
	case "end":
		code := l.Error
		if code == "" {
			code = "unknown"
		}
		s.term = &Error{Code: code}
		s.closeStream()
		s.fresh = false
		return Event{Kind: EventEnd, Err: s.term}, true
	}
	return Event{}, false
}

// backoffFor returns the wait before attempt k (1-based).
func (s *Subscription) backoffFor(k int) time.Duration {
	d := s.initial
	for i := 1; i < k && d < s.max; i++ {
		if d > s.max/2 {
			d = s.max
			break
		}
		d *= 2
	}
	return min(d, s.max)
}

// reconnect makes one attempt to replace the lost stream. It returns nil
// after an attempt that failed with a retryable error or succeeded.
func (s *Subscription) reconnect(ctx context.Context) error {
	k := s.attempt + 1
	if k > s.attempts {
		s.term = fmt.Errorf("%w after %d attempts: %w", ErrReconnect, s.attempts, s.lastErr)
		return s.term
	}
	t := time.NewTimer(s.backoffFor(k))
	select {
	case <-t.C:
	case <-ctx.Done():
		t.Stop()
		return ctx.Err()
	case <-s.base.Done():
		t.Stop()
		return ErrClosed
	}
	s.attempt = k
	path, err := checkSessionPath(s.runtimeDir, s.sid)
	if err == nil {
		dctx, cancel := context.WithCancel(ctx)
		stop := context.AfterFunc(s.base, cancel)
		var st Stream
		st, err = s.d.DialStream(dctx, path)
		stop()
		cancel()
		if err == nil {
			s.mu.Lock()
			if s.closed.Load() {
				s.mu.Unlock()
				_ = st.Close()
				return ErrClosed
			}
			s.st, s.fresh, s.locked = st, false, false
			s.mu.Unlock()
			return nil
		}
	}
	if s.closed.Load() {
		return ErrClosed
	}
	if cerr := ctx.Err(); cerr != nil {
		s.attempt--
		return cerr
	}
	for _, t := range []error{ErrForbidden, ErrBadRequest, ErrInvalidArgument, ErrProtocol} {
		if errors.Is(err, t) {
			s.term = err
			return err
		}
	}
	s.lastErr = err
	return nil
}

// WaitRev returns the first reset or state event whose revision is at least
// rev, typically the Rev of a Reply. If the current state is fresh and already
// reaches rev, it returns that event without reading. A lock, a disconnection
// or a session restart before rev is reached is reported with ErrStale; the
// event is returned with the error. A server end returns the server's error.
func (s *Subscription) WaitRev(ctx context.Context, rev uint64) (Event, error) {
	if rev == 0 {
		return Event{}, fmt.Errorf("%w: revision 0 (the reply has no revision)", ErrInvalidArgument)
	}
	if s.fresh && s.last.Rev >= rev {
		return s.last, nil
	}
	for {
		ev, err := s.Next(ctx)
		if err != nil {
			return Event{}, err
		}
		switch ev.Kind {
		case EventReset:
			if ev.Restarted {
				return ev, fmt.Errorf("%w: session restarted", ErrStale)
			}
			if ev.Rev >= rev {
				return ev, nil
			}
		case EventState:
			if ev.Rev >= rev {
				return ev, nil
			}
		case EventLocked:
			return ev, fmt.Errorf("%w: desktop locked", ErrStale)
		case EventDisconnected:
			return ev, fmt.Errorf("%w: %w", ErrStale, ev.Err)
		case EventEnd:
			return ev, ev.Err
		}
	}
}

// Current returns the last state and its revision. fresh is false before the
// first reset and after a lock or a disconnection, until the next reset. The
// state is read-only and shared with the last event. Like Next, it must not
// be called concurrently with it.
func (s *Subscription) Current() (st State, rev uint64, fresh bool) {
	if !s.haveRev {
		return State{}, 0, false
	}
	return s.last.State, s.last.Rev, s.fresh
}

// Close releases the stream and interrupts a Next in progress, which returns
// ErrClosed. It is idempotent.
func (s *Subscription) Close() error {
	s.once.Do(func() {
		s.closed.Store(true)
		s.baseCancel()
		s.mu.Lock()
		if s.st != nil {
			s.closeErr = s.st.Close()
		}
		s.mu.Unlock()
	})
	return s.closeErr
}
