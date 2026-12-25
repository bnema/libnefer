package control

import (
	"context"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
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

	backoffInitial, backoffMax time.Duration
	backoffAttempts            int
	backoffSet                 bool
}

// Option configures Dial and Subscribe.
type Option func(*dialConfig)

// WithRuntimeDir overrides $XDG_RUNTIME_DIR as the base of session sockets.
func WithRuntimeDir(dir string) Option {
	return func(c *dialConfig) { c.runtimeDir = dir }
}

type reqConfig struct {
	wait        WaitLevel
	waitSet     bool
	until       Until
	untilSet    bool
	timeout     time.Duration
	timeoutSet  bool
	target      string
	targetSet   bool
	windowID    uint64
	windowIDSet bool
	shot        any
	shotSet     bool
	shotErr     error
}

// ReqOption adjusts one request. An option that is supplied is always
// validated, even when its value is the zero value: an explicit empty Wait,
// WithUntil or Target is an error, not a no-op.
type ReqOption func(*reqConfig)

// Wait sets the wait level.
func Wait(l WaitLevel) ReqOption {
	return func(c *reqConfig) { c.wait, c.waitSet = l, true }
}

// WithUntil adds a predicate that must hold before the reply.
func WithUntil(u Until) ReqOption {
	return func(c *reqConfig) { c.until, c.untilSet = u, true }
}

// Timeout bounds the server-side wait: it must be positive and at most
// MaxTimeout.
func Timeout(d time.Duration) ReqOption {
	return func(c *reqConfig) { c.timeout, c.timeoutSet = d, true }
}

// Target selects the window mark a Do action applies to; it is sent as
// "mark:NAME". Do only.
func Target(mark string) ReqOption {
	return func(c *reqConfig) { c.target, c.targetSet = mark, true }
}

// TargetWindow selects the window ID a Do action applies to; it is sent as
// "id:N". The ID must be nonzero. Do only; cannot be combined with Target.
func TargetWindow(id uint64) ReqOption {
	return func(c *reqConfig) { c.windowID, c.windowIDSet = id, true }
}

// WithShot asks for a capture after the wait: every output when none is
// named, otherwise the listed ones. The output names are copied when the
// option is built.
func WithShot(outputs ...string) ReqOption {
	var shot any = true
	var bad error
	if len(outputs) > 0 {
		for _, o := range outputs {
			if o == "" {
				bad = fmt.Errorf("%w: empty output name in WithShot", ErrInvalidArgument)
			}
		}
		shot = append([]string(nil), outputs...)
	}
	return func(c *reqConfig) {
		c.shot, c.shotSet = shot, true
		if bad != nil && c.shotErr == nil {
			c.shotErr = bad
		}
	}
}

// Client talks to one NeferWL session. It is safe for concurrent use; calls
// are serialized, and a call waiting for its turn honors its context. After a
// transport or protocol error the Client is closed and nothing is ever
// re-sent.
//
// Do and the input methods return the Reply even when the server reports a
// failure. After ErrTimeout the reply is partial and the action may have run:
// check the state before retrying.
type Client struct {
	tr    Transport
	hello Hello
	admin map[string]struct{} // private: never exposed or mutated after Dial

	sem      chan struct{} // one request at a time
	done     chan struct{} // closed by Close
	once     sync.Once
	closeErr error
}

func newClient(tr Transport, h Hello) *Client {
	c := &Client{
		tr: tr, hello: h, admin: map[string]struct{}{},
		sem: make(chan struct{}, 1), done: make(chan struct{}),
	}
	for _, cmd := range h.Commands {
		if cmd.Kind == KindAdmin {
			c.admin[cmd.Name] = struct{}{}
		}
	}
	return c
}

// checkSessionPath rejects a session whose directories or socket node are
// missing or are symlinks. The runtime directory itself is trusted: the
// caller names it, and it must be private to the user.
func checkSessionPath(runtimeDir string, sid SessionID) (string, error) {
	path := SocketPath(runtimeDir, sid)
	sessions := filepath.Join(runtimeDir, "neferwl", "sessions")
	for _, p := range []string{
		filepath.Join(runtimeDir, "neferwl"),
		sessions,
		filepath.Dir(path),
		path,
	} {
		fi, err := os.Lstat(p)
		if err != nil {
			if errors.Is(err, os.ErrNotExist) {
				return "", fmt.Errorf("%w: %s does not exist", ErrSessionNotFound, p)
			}
			return "", fmt.Errorf("neferwl: stat %s: %w", p, err)
		}
		if fi.Mode()&os.ModeSymlink != 0 {
			return "", fmt.Errorf("%w: %s is a symbolic link", ErrSessionNotFound, p)
		}
	}
	return path, nil
}

// resolveSession parses id, applies opts and checks the runtime directory.
func resolveSession(id string, opts []Option) (dialConfig, SessionID, error) {
	sid, err := ParseSessionID(id)
	if err != nil {
		return dialConfig{}, "", err
	}
	cfg := dialConfig{runtimeDir: os.Getenv("XDG_RUNTIME_DIR")}
	for _, o := range opts {
		o(&cfg)
	}
	if cfg.runtimeDir == "" {
		return dialConfig{}, "", fmt.Errorf("%w: no runtime directory", ErrSessionNotFound)
	}
	if !filepath.IsAbs(cfg.runtimeDir) {
		return dialConfig{}, "", fmt.Errorf("%w: runtime directory %q is not absolute", ErrInvalidArgument, cfg.runtimeDir)
	}
	return cfg, sid, nil
}

// Dial connects to the session id and performs the hello handshake. The
// runtime directory must be an absolute path and private to the user: it is the
// trust boundary. A missing or symlinked directory or socket below it is
// ErrSessionNotFound.
func Dial(ctx context.Context, d Dialer, id string, opts ...Option) (*Client, error) {
	cfg, sid, err := resolveSession(id, opts)
	if err != nil {
		return nil, err
	}
	path, err := checkSessionPath(cfg.runtimeDir, sid)
	if err != nil {
		return nil, err
	}
	tr, err := d.Dial(ctx, path)
	if err != nil {
		return nil, err
	}
	rep, err := tr.RoundTrip(ctx, Request{Op: OpHello})
	if err != nil {
		_ = tr.Close()
		return nil, err
	}
	if !rep.OK || rep.V != protocolVersion {
		_ = tr.Close()
		return nil, fmt.Errorf("%w: server reports v=%d", ErrIncompatibleVersion, rep.V)
	}
	return newClient(tr, rep.Hello()), nil
}

// Hello returns a copy of the handshake information; changing it does not
// affect the client.
func (c *Client) Hello() Hello { return c.hello.clone() }

// Close releases the connection and interrupts a call in progress, which
// then returns ErrClosed. It does not wait for that call and is idempotent.
func (c *Client) Close() error {
	c.once.Do(func() {
		close(c.done)
		c.closeErr = c.tr.Close()
	})
	return c.closeErr
}

func (c *Client) isClosed() bool {
	select {
	case <-c.done:
		return true
	default:
		return false
	}
}

// acquire waits for this call's turn. A call whose context ends first, or
// that finds the client closed, never reaches the transport.
func (c *Client) acquire(ctx context.Context) error {
	if c.isClosed() {
		return ErrClosed
	}
	select {
	case c.sem <- struct{}{}:
	case <-ctx.Done():
		return ctx.Err()
	case <-c.done:
		return ErrClosed
	}
	if c.isClosed() {
		<-c.sem
		return ErrClosed
	}
	if err := ctx.Err(); err != nil {
		<-c.sem
		return err
	}
	return nil
}

// send performs exactly one round trip. A transport error closes the client.
// A failed reply is returned together with its *Error; the client stays
// usable. A context error returned unwrapped (identical to ctx.Err()) means
// nothing was sent, so the client stays open; any other error closes it.
func (c *Client) send(ctx context.Context, req Request) (Reply, error) {
	// The transport assigns the id; size the line with the widest one.
	probe := req
	probe.ID = math.MaxInt64
	if _, err := EncodeRequestLine(probe); err != nil {
		return Reply{}, err
	}
	if err := c.acquire(ctx); err != nil {
		return Reply{}, err
	}
	defer func() { <-c.sem }()
	rep, err := c.tr.RoundTrip(ctx, req)
	if err != nil {
		if cerr := ctx.Err(); cerr != nil && err == cerr {
			// Unwrapped ctx.Err(): the Transport contract says nothing was written.
			return Reply{}, err
		}
		if c.isClosed() {
			return Reply{}, ErrClosed
		}
		_ = c.Close()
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
	if cfg.shotErr != nil {
		return req, cfg.shotErr
	}
	if cfg.waitSet {
		if !cfg.wait.Valid() {
			return req, fmt.Errorf("%w: unknown wait level %q", ErrInvalidArgument, cfg.wait)
		}
		req.Wait = cfg.wait
	}
	if cfg.untilSet {
		if err := cfg.until.Validate(); err != nil {
			return req, err
		}
		req.Until = cfg.until
	}
	if cfg.timeoutSet {
		if cfg.timeout <= 0 {
			return req, fmt.Errorf("%w: timeout must be positive", ErrInvalidArgument)
		}
		if err := ValidateTimeout(cfg.timeout); err != nil {
			return req, err
		}
		req.Timeout = cfg.timeout.String()
	}
	if (cfg.targetSet || cfg.windowIDSet) && !allowTarget {
		return req, fmt.Errorf("%w: target applies to Do only", ErrInvalidArgument)
	}
	if cfg.targetSet && cfg.windowIDSet {
		return req, fmt.Errorf("%w: Target and TargetWindow cannot be combined", ErrInvalidArgument)
	}
	if cfg.targetSet {
		if !ValidMarkName(cfg.target) {
			return req, fmt.Errorf("%w: invalid mark name %q", ErrInvalidArgument, cfg.target)
		}
		req.Target = "mark:" + cfg.target
	}
	if cfg.windowIDSet {
		if cfg.windowID == 0 {
			return req, fmt.Errorf("%w: window ID must be nonzero", ErrInvalidArgument)
		}
		req.Target = "id:" + strconv.FormatUint(cfg.windowID, 10)
	}
	if cfg.shotSet {
		req.Shot = cfg.shot
	}
	return req, nil
}

// Do runs a catalogue action such as "focus-workspace 2", or several
// separated by ";". "quit" and every action the server lists as admin are
// refused with ErrNotAllowed when they appear in any segment, before
// anything is sent. Unknown names are sent through; the server answers
// unknown-command.
func (c *Client) Do(ctx context.Context, action string, opts ...ReqOption) (Reply, error) {
	if strings.ContainsAny(action, "\r\n\x00") {
		return Reply{}, fmt.Errorf("%w: action contains control characters", ErrInvalidArgument)
	}
	action = strings.TrimSpace(action)
	segments := 0
	for _, seg := range strings.Split(action, ";") {
		fields := strings.Fields(seg)
		if len(fields) == 0 {
			continue
		}
		segments++
		name := fields[0]
		if name == "quit" {
			return Reply{}, fmt.Errorf("%w: quit", ErrNotAllowed)
		}
		if _, admin := c.admin[name]; admin {
			return Reply{}, fmt.Errorf("%w: %s is an admin command", ErrNotAllowed, name)
		}
	}
	if segments == 0 {
		return Reply{}, fmt.Errorf("%w: empty action", ErrInvalidArgument)
	}
	req, err := buildReq(Request{Op: OpDo, Action: action}, opts, true)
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
// the server default. When the server reports a failure, the shots it did take
// are returned with the error. A reply is capped at 1 MiB, which an inline
// capture of a large output can exceed: that is ErrProtocol and closes the
// client.
func (c *Client) Shot(ctx context.Context, outputs []string, inline bool, timeout time.Duration) ([]Shot, error) {
	if err := ValidateTimeout(timeout); err != nil {
		return nil, err
	}
	for _, o := range outputs {
		if o == "" {
			return nil, fmt.Errorf("%w: empty output name", ErrInvalidArgument)
		}
	}
	req := Request{Op: OpShot, Outputs: outputs, Inline: inline}
	if timeout > 0 {
		req.Timeout = timeout.String()
	}
	rep, err := c.send(ctx, req)
	return rep.Shots, err
}
