package control

import (
	"encoding/json"
	"fmt"
	"slices"
)

// Wire operations.
const (
	OpHello  = "hello"
	OpQuery  = "query"
	OpDo     = "do"
	OpInject = "inject"
	OpShot   = "shot"

	// OpSubscribe starts the state event stream.
	OpSubscribe = "subscribe"
)

// Inject kinds.
const (
	KindKey     = "key"
	KindPress   = "press"
	KindRelease = "release"
	KindType    = "type"
	KindPointer = "pointer"
	KindSwipe   = "swipe"
)

// Request is one flat request line. Zero fields are omitted.
type Request struct {
	ID      int64     `json:"id,omitempty"`
	Op      string    `json:"op"`
	Action  string    `json:"action,omitempty"`
	What    string    `json:"what,omitempty"`
	Wait    WaitLevel `json:"wait,omitempty"`
	Until   Until     `json:"until,omitempty"`
	Target  string    `json:"target,omitempty"`
	Timeout string    `json:"timeout,omitempty"` // Go duration, e.g. "300ms"
	Kind    string    `json:"kind,omitempty"`
	Combo   string    `json:"combo,omitempty"`
	Text    string    `json:"text,omitempty"`
	Cmd     string    `json:"cmd,omitempty"`
	Args    []string  `json:"args,omitempty"`
	Fingers int       `json:"fingers,omitempty"`
	Dir     string    `json:"dir,omitempty"`
	// Shot is a piggyback capture on do/inject: true, false or a list of
	// output names.
	Shot    any      `json:"shot,omitempty"`
	Outputs []string `json:"outputs,omitempty"`
	Inline  bool     `json:"inline,omitempty"`
}

// Diff lists changes since the request. Unchanged parts are empty.
// FocusFrom and FocusTo are window IDs, 0 meaning no window; they are only
// meaningful when FocusChanged is true.
type Diff struct {
	Mapped       []uint64 `json:"mapped,omitempty"`
	Unmapped     []uint64 `json:"unmapped,omitempty"`
	FocusFrom    uint64   `json:"focus_from"`
	FocusTo      uint64   `json:"focus_to"`
	FocusChanged bool     `json:"focus_changed"`
	Workspaces   []string `json:"workspaces,omitempty"`
}

// MarshalJSON writes the diff the way the server does: focus_from, focus_to
// and focus_changed show up only for a focus change, and then all three, even
// when focus_from is 0 (nothing was focused before).
func (d Diff) MarshalJSON() ([]byte, error) {
	out := struct {
		Mapped     []uint64 `json:"mapped,omitempty"`
		Unmapped   []uint64 `json:"unmapped,omitempty"`
		Workspaces []string `json:"workspaces,omitempty"`
	}{d.Mapped, d.Unmapped, d.Workspaces}
	if !d.FocusChanged {
		return json.Marshal(out)
	}
	withFocus := struct {
		Mapped       []uint64 `json:"mapped,omitempty"`
		Unmapped     []uint64 `json:"unmapped,omitempty"`
		FocusFrom    uint64   `json:"focus_from"`
		FocusTo      uint64   `json:"focus_to"`
		FocusChanged bool     `json:"focus_changed"`
		Workspaces   []string `json:"workspaces,omitempty"`
	}{out.Mapped, out.Unmapped, d.FocusFrom, d.FocusTo, true, out.Workspaces}
	return json.Marshal(withFocus)
}

// Shot is one captured output.
type Shot struct {
	Output string `json:"output"`
	Path   string `json:"path"`
	Seq    uint64 `json:"seq"`
	PNG    []byte `json:"png,omitempty"` // base64 on the wire
}

// Command is one entry of the server's command catalogue.
type Command struct {
	Name    string   `json:"name"`
	Arg     string   `json:"arg"`
	Kind    string   `json:"kind"`
	Caps    []string `json:"caps"`
	Summary string   `json:"summary"`
}

// KindAdmin is the catalogue kind of administrative commands.
const KindAdmin = "admin"

// Hello is the server's handshake information.
type Hello struct {
	Version  int
	Caps     []string
	Commands []Command
	// Events lists the stream event kinds the server supports, whatever the
	// caller's caps. nil means an older server that does not send the list;
	// an empty list means a server without subscriptions.
	Events []string
}

// Reply is one reply line. A failed reply still carries the state.
type Reply struct {
	ID        int64     `json:"id"` // 0 when the server sent null
	OK        bool      `json:"ok"`
	Done      WaitLevel `json:"done"`
	Diff      Diff      `json:"diff"`
	State     State     `json:"state"`
	Rev       uint64    `json:"rev,omitempty"` // 0 without read access
	Late      []uint64  `json:"late"`
	ErrorCode string    `json:"error,omitempty"`
	Detail    string    `json:"detail,omitempty"`
	Shots     []Shot    `json:"shots,omitempty"`

	// Hello replies only.
	V        int       `json:"v,omitempty"`
	Caps     []string  `json:"caps,omitempty"`
	Commands []Command `json:"commands,omitempty"`
	// Events keeps an explicit [] (omitzero drops only nil): an empty list
	// and an absent one mean different servers.
	Events []string `json:"events,omitzero"`
}

// EventLine is one subscription line as sent by the server. State keeps the
// raw object; its capacity is reused across decodes.
type EventLine struct {
	Event   string          `json:"event"`
	Rev     uint64          `json:"rev,omitempty"`
	Prev    uint64          `json:"prev,omitempty"`
	Reset   bool            `json:"reset,omitempty"`
	Virtual bool            `json:"virtual,omitempty"`
	Changed Changes         `json:"changed,omitempty"`
	Error   string          `json:"error,omitempty"`
	State   json.RawMessage `json:"state,omitempty"`
}

// Hello extracts the handshake information from a hello reply. The result
// does not share memory with the reply.
func (r Reply) Hello() Hello {
	return Hello{Version: r.V, Caps: r.Caps, Commands: r.Commands, Events: r.Events}.clone()
}

// TagsVirtualInput reports whether the server advertises the "input-virtual"
// token, distinguishing virtual input from plain input events.
func (h Hello) TagsVirtualInput() bool {
	return slices.Contains(h.Events, "input-virtual")
}

// clone returns a deep copy of h.
func (h Hello) clone() Hello {
	out := Hello{Version: h.Version, Caps: append([]string(nil), h.Caps...), Events: slices.Clone(h.Events)}
	if h.Commands != nil {
		out.Commands = make([]Command, len(h.Commands))
		for i, c := range h.Commands {
			c.Caps = append([]string(nil), c.Caps...)
			out.Commands[i] = c
		}
	}
	return out
}

// MaxRequestBytes bounds one encoded request line, newline included. A
// request must stay strictly below it.
const MaxRequestBytes = 1 << 20

// EncodeRequestLine encodes req as one JSON line, newline included. A line
// that reaches MaxRequestBytes is refused with ErrInvalidArgument.
func EncodeRequestLine(req Request) ([]byte, error) {
	b, err := json.Marshal(req)
	if err != nil {
		return nil, fmt.Errorf("%w: encode request: %v", ErrInvalidArgument, err)
	}
	b = append(b, '\n')
	if len(b) >= MaxRequestBytes {
		return nil, fmt.Errorf("%w: request is %d bytes, limit is %d", ErrInvalidArgument, len(b), MaxRequestBytes)
	}
	return b, nil
}

// State is a typed subset of the compositor state. Raw holds the complete
// JSON object; unknown fields are ignored by the typed part.
type State struct {
	Output     string      `json:"output"`
	Mode       string      `json:"mode"`
	Help       bool        `json:"help"`
	StashScope string      `json:"stash_scope"`
	Outputs    []Output    `json:"outputs"`
	Window     *Window     `json:"window"` // focused window, nil when none
	Windows    []Window    `json:"windows"`
	Workspaces []Workspace `json:"workspaces"`

	Raw json.RawMessage `json:"-"`
}

// FocusedID returns the focused window ID, or 0 when none.
func (s State) FocusedID() uint64 {
	if s.Window == nil {
		return 0
	}
	return s.Window.ID
}

// UnmarshalJSON decodes the typed subset and keeps the raw object.
func (s *State) UnmarshalJSON(b []byte) error {
	type plain State
	var p plain
	if err := json.Unmarshal(b, &p); err != nil {
		return err
	}
	*s = State(p)
	s.Raw = append(json.RawMessage(nil), b...)
	return nil
}

// MarshalJSON emits Raw when set, so unknown fields survive a round trip.
func (s State) MarshalJSON() ([]byte, error) {
	if len(s.Raw) > 0 {
		return s.Raw, nil
	}
	type plain State
	return json.Marshal(plain(s))
}

// Output is a compositor output. X, Y, Width and Height are in the global
// logical layout. A server without geometry leaves them and Scale at zero.
type Output struct {
	Name        string  `json:"name"`
	Active      int     `json:"active"`
	Count       int     `json:"count"`
	Workspace   string  `json:"workspace"`
	WorkspaceID string  `json:"workspace_id"`
	X           int     `json:"x"`
	Y           int     `json:"y"`
	Width       int     `json:"width"`
	Height      int     `json:"height"`
	Scale       float64 `json:"scale"`
}

// Workspace is a workspace.
type Workspace struct {
	ID       string   `json:"id"`
	Number   int      `json:"number"`
	Name     string   `json:"name"`
	Output   string   `json:"output"`
	Visible  bool     `json:"visible"`
	Focused  uint64   `json:"focused"`
	Overflow string   `json:"overflow"`
	Cover    uint64   `json:"cover"`
	Columns  []Column `json:"columns"`
}

// Rect is a rectangle in output-local logical pixels.
type Rect struct {
	X      float64 `json:"x"`
	Y      float64 `json:"y"`
	Width  float64 `json:"width"`
	Height float64 `json:"height"`
}

// Column is a workspace column in output-local logical pixels.
type Column struct {
	X       float64 `json:"x"`
	Y       float64 `json:"y"`
	Width   float64 `json:"width"`
	Height  float64 `json:"height"`
	Tabbed  bool    `json:"tabbed"`
	Active  int     `json:"active"` // 1-based visible tab, or 0 when not tabbed
	Windows []Tile  `json:"windows"`
}

// Tile is a tiled window's geometry in output-local logical pixels.
type Tile struct {
	ID     uint64  `json:"id"`
	X      float64 `json:"x"`
	Y      float64 `json:"y"`
	Width  float64 `json:"width"`
	Height float64 `json:"height"`
}

// Window is a mapped window. Fields not listed here stay available in
// State.Raw.
type Window struct {
	ID                 uint64   `json:"id"`
	AppID              string   `json:"app_id"`
	PID                int      `json:"pid"`
	Output             string   `json:"output"`
	Workspace          int      `json:"workspace"`
	WorkspaceID        string   `json:"workspace_id"`
	Visible            bool     `json:"visible"`
	Sandbox            string   `json:"sandbox"`
	ContentType        string   `json:"content_type"`
	Xwayland           bool     `json:"xwayland"`
	IdleInhibit        bool     `json:"idle_inhibit"`
	ShortcutsInhibited bool     `json:"shortcuts_inhibited"`
	PointerConstraint  string   `json:"pointer_constraint"`
	Rect               *Rect    `json:"rect"` // nil when no floating rect is reported
	Floating           bool     `json:"floating"`
	Fullscreen         bool     `json:"fullscreen"`
	StashIndex         int      `json:"stash_index"`
	StashCount         int      `json:"stash_count"`
	Column             int      `json:"column"`
	Row                int      `json:"row"`
	Hidden             bool     `json:"hidden"`
	Marks              []string `json:"marks"`
}
