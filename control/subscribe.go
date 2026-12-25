package control

import (
	"bytes"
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
	// EventInput reports non-control user input: physical devices, Wayland
	// virtual devices, or text an input method commits (not its preedit).
	// With "input-virtual" advertised in Hello.Events, Event.Virtual is true
	// for virtual input and plain input is physical. Without the token,
	// Event.Virtual is always false and plain input may come from virtual devices.
	// Control-socket injection (Key, Type, ...) never produces it, even when
	// an input method commits text for injected keys. The server sends at
	// most one event per 100 ms per source (physical, virtual) and nothing
	// while locked or without read. It carries no key, text or pointer data,
	// no Rev and no State, and does not change Current().
	EventInput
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
	case EventInput:
		return "input"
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
	// Virtual means the EventInput came from a Wayland virtual keyboard or
	// pointer, not from a physical device or input method.
	Virtual bool
	Err     error // EventEnd: the server's *Error; EventDisconnected: the cause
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
// ErrReconnect. A connection is confirmed by a reset followed by a valid state
// or locked line, or by staying up for at least max after its reset; a reset
// alone, or a connection that fails sooner, does not clear the budget.
// attempts 0 disables reconnection. Dial ignores it. Defaults: 100ms, 5s, 10.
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
	resetAt time.Time // when the current connection delivered its reset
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
// with bounded backoff; any reset after a disconnect voids earlier revs. Call
// it promptly: the server drops a subscriber it cannot write to for 2 seconds.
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
	if s.fresh && time.Since(s.resetAt) >= s.max {
		s.attempt = 0 // the connection outlived the longest backoff: it was healthy
	}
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
	switch s.line.Event {
	case "state":
		if s.line.Reset {
			return s.handleReset(), true
		}
		return s.handleState(), true
	case "locked":
		return s.handleLocked()
	case "end":
		return s.handleEnd(), true
	case "input":
		return Event{Kind: EventInput, Virtual: s.line.Virtual}, true
	}
	return Event{}, false
}

// decodeLineState decodes the state of s.line, or returns the protocol error.
func (s *Subscription) decodeLineState() (State, error) {
	var st State
	if len(bytes.TrimSpace(s.line.State)) == 0 || string(bytes.TrimSpace(s.line.State)) == "null" {
		return st, protocolErr("state line without state")
	}
	if err := json.Unmarshal(s.line.State, &st); err != nil {
		return st, protocolErr("decode state: %v", err)
	}
	return st, nil
}

func (s *Subscription) handleReset() Event {
	l := &s.line
	if l.Rev == 0 {
		return s.lose(protocolErr("zero rev"))
	}
	st, err := s.decodeLineState()
	if err != nil {
		return s.lose(err)
	}
	ev := Event{Kind: EventReset, Rev: l.Rev, State: st,
		Restarted: s.haveRev && l.Rev < s.last.Rev}
	s.last, s.haveRev, s.fresh, s.locked = ev, true, true, false
	s.resetAt = time.Now()
	return ev
}

func (s *Subscription) handleState() Event {
	l := &s.line
	switch {
	case !s.fresh:
		return s.lose(protocolErr("state line before reset"))
	case l.Prev != s.last.Rev:
		return s.lose(protocolErr("prev %d, last rev %d", l.Prev, s.last.Rev))
	case l.Rev <= l.Prev:
		return s.lose(protocolErr("rev %d not above prev %d", l.Rev, l.Prev))
	}
	st, err := s.decodeLineState()
	if err != nil {
		return s.lose(err)
	}
	ev := Event{Kind: EventState, Rev: l.Rev, Prev: l.Prev, Changed: l.Changed, State: st}
	s.last = ev
	s.attempt = 0 // a reset followed by a valid line confirms the connection
	return ev
}

func (s *Subscription) handleLocked() (Event, bool) {
	if s.locked {
		return Event{}, false // consecutive duplicate
	}
	if s.fresh {
		s.attempt = 0
	}
	s.locked, s.fresh = true, false
	return Event{Kind: EventLocked}, true
}

func (s *Subscription) handleEnd() Event {
	code := s.line.Error
	if code == "" {
		code = "unknown"
	}
	s.term = &Error{Code: code}
	s.closeStream()
	s.fresh = false
	return Event{Kind: EventEnd, Err: s.term}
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
	err := s.redial(ctx)
	if err == nil {
		return nil
	}
	if errors.Is(err, errClosedDuringDial) {
		return ErrClosed
	}
	if s.closed.Load() {
		return ErrClosed
	}
	if cerr := ctx.Err(); cerr != nil {
		s.attempt--
		return cerr
	}
	if terr := classifyDialErr(err); terr != nil {
		s.term = terr
		return terr
	}
	s.lastErr = err
	return nil
}

var errClosedDuringDial = errors.New("closed during dial")

// redial dials a new stream and installs it, unless Close won the race.
func (s *Subscription) redial(ctx context.Context) error {
	path, err := checkSessionPath(s.runtimeDir, s.sid)
	if err != nil {
		return err
	}
	dctx, cancel := context.WithCancel(ctx)
	stop := context.AfterFunc(s.base, cancel)
	st, err := s.d.DialStream(dctx, path)
	stop()
	cancel()
	if err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed.Load() {
		_ = st.Close()
		return errClosedDuringDial
	}
	s.st, s.fresh, s.locked = st, false, false
	return nil
}

// classifyDialErr returns err when a failed dial cannot be fixed by retrying
// (a refusal, a bad request or a malformed ack), nil when it is retryable.
func classifyDialErr(err error) error {
	for _, t := range []error{ErrForbidden, ErrBadRequest, ErrInvalidArgument, ErrProtocol} {
		if errors.Is(err, t) {
			return err
		}
	}
	return nil
}

// WaitRev returns the first reset or state event whose revision is at least
// rev, typically the Rev of a Reply. If the current state is fresh and already
// reaches rev, it returns that event without reading. A lock, a disconnection
// or a session restart before rev is reached is reported with ErrStale; the
// event is returned with the error. Input events are skipped. A server end
// returns the server's error.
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
