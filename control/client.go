package control

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"
)

const (
	protocolVersion = 1
	maxComboBytes   = 256
	maxTextRunes    = 4096
)

type dialConfig struct {
	runtimeDir string
}

// Option configures Dial.
type Option func(*dialConfig)

// WithRuntimeDir overrides $XDG_RUNTIME_DIR as the base of session sockets.
func WithRuntimeDir(dir string) Option {
	return func(c *dialConfig) { c.runtimeDir = dir }
}

type reqConfig struct {
	wait    WaitLevel
	until   Until
	timeout time.Duration
	target  string
	shot    any
}

// ReqOption adjusts one request.
type ReqOption func(*reqConfig)

// Wait sets the wait level.
func Wait(l WaitLevel) ReqOption { return func(c *reqConfig) { c.wait = l } }

// WithUntil adds a predicate that must hold before the reply.
func WithUntil(u Until) ReqOption { return func(c *reqConfig) { c.until = u } }

// Timeout bounds the server-side wait (at most MaxTimeout).
func Timeout(d time.Duration) ReqOption { return func(c *reqConfig) { c.timeout = d } }

// Target selects the window mark a Do action applies to; it is sent as
// "mark:NAME". Do only.
func Target(mark string) ReqOption { return func(c *reqConfig) { c.target = mark } }

// WithShot asks for a capture after the wait: every output when none is
// named, otherwise the listed ones.
func WithShot(outputs ...string) ReqOption {
	return func(c *reqConfig) {
		if len(outputs) == 0 {
			c.shot = true
			return
		}
		c.shot = append([]string(nil), outputs...)
	}
}

// Client talks to one NeferWL session. It is safe for concurrent use; calls
// are serialized. After a transport or protocol error the Client is closed
// and nothing is ever re-sent.
type Client struct {
	mu     sync.Mutex
	tr     Transport
	hello  Hello
	closed bool
}

// Dial connects to the session id and performs the hello handshake.
func Dial(ctx context.Context, d Dialer, id string, opts ...Option) (*Client, error) {
	sid, err := ParseSessionID(id)
	if err != nil {
		return nil, err
	}
	cfg := dialConfig{runtimeDir: os.Getenv("XDG_RUNTIME_DIR")}
	for _, o := range opts {
		o(&cfg)
	}
	if cfg.runtimeDir == "" {
		return nil, fmt.Errorf("%w: no runtime directory", ErrSessionNotFound)
	}
	path := SocketPath(cfg.runtimeDir, sid)
	if _, err := os.Stat(path); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, fmt.Errorf("%w: %s", ErrSessionNotFound, path)
		}
		return nil, fmt.Errorf("neferwl: stat %s: %w", path, err)
	}
	tr, err := d.Dial(ctx, path)
	if err != nil {
		return nil, err
	}
	c := &Client{tr: tr}
	rep, err := tr.RoundTrip(ctx, Request{Op: OpHello})
	if err != nil {
		_ = tr.Close()
		return nil, err
	}
	if !rep.OK || rep.V != protocolVersion {
		_ = tr.Close()
		return nil, fmt.Errorf("%w: server reports v=%d", ErrIncompatibleVersion, rep.V)
	}
	c.hello = rep.Hello()
	return c, nil
}

// Hello returns the handshake information.
func (c *Client) Hello() Hello { return c.hello }

// Close releases the connection. It is idempotent.
func (c *Client) Close() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.closeLocked()
}

func (c *Client) closeLocked() error {
	if c.closed {
		return nil
	}
	c.closed = true
	return c.tr.Close()
}

// send performs exactly one round trip. Transport errors close the client.
// A failed reply is returned together with its *Error; the client stays
// usable.
func (c *Client) send(ctx context.Context, req Request) (Reply, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closed {
		return Reply{}, ErrClosed
	}
	rep, err := c.tr.RoundTrip(ctx, req)
	if err != nil {
		_ = c.closeLocked()
		return Reply{}, err
	}
	return rep, rep.Err()
}

// State returns the current compositor state.
func (c *Client) State(ctx context.Context) (State, error) {
	rep, err := c.send(ctx, Request{Op: OpQuery, What: "state"})
	return rep.State, err
}

func buildReq(req Request, opts []ReqOption, allowTarget bool) (Request, error) {
	var cfg reqConfig
	for _, o := range opts {
		o(&cfg)
	}
	if cfg.wait != "" {
		if !cfg.wait.Valid() {
			return req, fmt.Errorf("%w: unknown wait level %q", ErrInvalidArgument, cfg.wait)
		}
		req.Wait = cfg.wait
	}
	if cfg.until != "" {
		if err := cfg.until.Validate(); err != nil {
			return req, err
		}
		req.Until = cfg.until
	}
	if err := ValidateTimeout(cfg.timeout); err != nil {
		return req, err
	}
	if cfg.timeout > 0 {
		req.Timeout = cfg.timeout.String()
	}
	if cfg.target != "" {
		if !allowTarget {
			return req, fmt.Errorf("%w: target applies to Do only", ErrInvalidArgument)
		}
		if !ValidMarkName(cfg.target) {
			return req, fmt.Errorf("%w: invalid mark name %q", ErrInvalidArgument, cfg.target)
		}
		req.Target = "mark:" + cfg.target
	}
	req.Shot = cfg.shot
	return req, nil
}

// Do runs a catalogue action such as "focus-workspace 2". The action "quit"
// and any action the server lists as admin are refused with ErrNotAllowed.
// Unknown names are sent through; the server answers unknown-command.
func (c *Client) Do(ctx context.Context, action string, opts ...ReqOption) (Reply, error) {
	name, _, _ := strings.Cut(strings.TrimSpace(action), " ")
	if name == "" {
		return Reply{}, fmt.Errorf("%w: empty action", ErrInvalidArgument)
	}
	if strings.ContainsAny(action, "\r\n\x00") {
		return Reply{}, fmt.Errorf("%w: action contains control characters", ErrInvalidArgument)
	}
	if name == "quit" {
		return Reply{}, fmt.Errorf("%w: %s", ErrNotAllowed, name)
	}
	for _, cmd := range c.hello.Commands {
		if cmd.Name == name && cmd.Kind == KindAdmin {
			return Reply{}, fmt.Errorf("%w: %s is an admin command", ErrNotAllowed, name)
		}
	}
	req, err := buildReq(Request{Op: OpDo, Action: strings.TrimSpace(action)}, opts, true)
	if err != nil {
		return Reply{}, err
	}
	return c.send(ctx, req)
}

func (c *Client) inject(ctx context.Context, req Request, opts []ReqOption) (Reply, error) {
	req.Op = OpInject
	req, err := buildReq(req, opts, false)
	if err != nil {
		return Reply{}, err
	}
	return c.send(ctx, req)
}

func validCombo(combo string) error {
	if combo == "" {
		return fmt.Errorf("%w: empty combo", ErrInvalidArgument)
	}
	if len(combo) > maxComboBytes {
		return fmt.Errorf("%w: combo longer than %d bytes", ErrInvalidArgument, maxComboBytes)
	}
	return nil
}

// Key presses and releases a combination such as "Super+Return".
func (c *Client) Key(ctx context.Context, combo string, o ...ReqOption) (Reply, error) {
	return c.combo(ctx, KindKey, combo, o)
}

// Press presses a combination and keeps it down.
func (c *Client) Press(ctx context.Context, combo string, o ...ReqOption) (Reply, error) {
	return c.combo(ctx, KindPress, combo, o)
}

// Release releases a combination, in reverse order.
func (c *Client) Release(ctx context.Context, combo string, o ...ReqOption) (Reply, error) {
	return c.combo(ctx, KindRelease, combo, o)
}

func (c *Client) combo(ctx context.Context, kind, combo string, o []ReqOption) (Reply, error) {
	if err := validCombo(combo); err != nil {
		return Reply{}, err
	}
	return c.inject(ctx, Request{Kind: kind, Combo: combo}, o)
}

// Type types text through the session keymap.
func (c *Client) Type(ctx context.Context, text string, o ...ReqOption) (Reply, error) {
	if text == "" {
		return Reply{}, fmt.Errorf("%w: empty text", ErrInvalidArgument)
	}
	if utf8.RuneCountInString(text) > maxTextRunes {
		return Reply{}, fmt.Errorf("%w: text longer than %d runes", ErrInvalidArgument, maxTextRunes)
	}
	return c.inject(ctx, Request{Kind: KindType, Text: text}, o)
}

// PointerMove moves the pointer to global logical coordinates.
func (c *Client) PointerMove(ctx context.Context, x, y int, o ...ReqOption) (Reply, error) {
	return c.inject(ctx, Request{Kind: KindPointer, Cmd: "move", Args: []string{strconv.Itoa(x), strconv.Itoa(y)}}, o)
}

// PointerClick clicks a button: left, right or middle.
func (c *Client) PointerClick(ctx context.Context, button string, o ...ReqOption) (Reply, error) {
	return c.button(ctx, "click", button, o)
}

// PointerDown presses a button.
func (c *Client) PointerDown(ctx context.Context, button string, o ...ReqOption) (Reply, error) {
	return c.button(ctx, "down", button, o)
}

// PointerUp releases a button.
func (c *Client) PointerUp(ctx context.Context, button string, o ...ReqOption) (Reply, error) {
	return c.button(ctx, "up", button, o)
}

func (c *Client) button(ctx context.Context, cmd, button string, o []ReqOption) (Reply, error) {
	switch button {
	case "left", "right", "middle":
	default:
		return Reply{}, fmt.Errorf("%w: button %q", ErrInvalidArgument, button)
	}
	return c.inject(ctx, Request{Kind: KindPointer, Cmd: cmd, Args: []string{button}}, o)
}

// Swipe performs a touchpad swipe with 3 or 4 fingers: up, down, left or right.
func (c *Client) Swipe(ctx context.Context, fingers int, dir string, o ...ReqOption) (Reply, error) {
	if fingers != 3 && fingers != 4 {
		return Reply{}, fmt.Errorf("%w: fingers must be 3 or 4", ErrInvalidArgument)
	}
	switch dir {
	case "up", "down", "left", "right":
	default:
		return Reply{}, fmt.Errorf("%w: direction %q", ErrInvalidArgument, dir)
	}
	return c.inject(ctx, Request{Kind: KindSwipe, Fingers: fingers, Dir: dir}, o)
}

// Shot captures outputs (all when empty). With inline the PNG bytes are
// returned in Shot.PNG; the file is written either way. A zero timeout uses
// the server default.
func (c *Client) Shot(ctx context.Context, outputs []string, inline bool, timeout time.Duration) ([]Shot, error) {
	if err := ValidateTimeout(timeout); err != nil {
		return nil, err
	}
	req := Request{Op: OpShot, Outputs: outputs, Inline: inline}
	if timeout > 0 {
		req.Timeout = timeout.String()
	}
	rep, err := c.send(ctx, req)
	return rep.Shots, err
}
