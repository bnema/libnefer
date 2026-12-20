package control_test

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/stretchr/testify/mock"

	"bnema.dev/libnefer/control"
	controlmocks "bnema.dev/libnefer/internal/mocks/control"
)

// wirePairs returns the request/reply line pairs of one recorded file.
func wirePairs(t *testing.T, file string) [][2][]byte {
	t.Helper()
	f, err := os.Open(filepath.Join("testdata", "wire", file))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	sc.Buffer(nil, 1<<22)
	var lines [][]byte
	for sc.Scan() {
		lines = append(lines, bytes.Clone(sc.Bytes()))
	}
	if err := sc.Err(); err != nil {
		t.Fatal(err)
	}
	if len(lines) == 0 || len(lines)%2 != 0 {
		t.Fatalf("%s: %d lines, want request/reply pairs", file, len(lines))
	}
	var out [][2][]byte
	for i := 0; i < len(lines); i += 2 {
		out = append(out, [2][]byte{lines[i], lines[i+1]})
	}
	return out
}

func wireFiles(t *testing.T) []string {
	t.Helper()
	m, err := filepath.Glob(filepath.Join("testdata", "wire", "*.jsonl"))
	if err != nil || len(m) == 0 {
		t.Fatalf("no fixtures: %v", err)
	}
	for i := range m {
		m[i] = filepath.Base(m[i])
	}
	return m
}

func normalize(t *testing.T, b []byte) any {
	t.Helper()
	var v any
	if err := json.Unmarshal(b, &v); err != nil {
		t.Fatal(err)
	}
	return v
}

func jsonEqual(t *testing.T, a, b []byte) bool {
	t.Helper()
	x, _ := json.Marshal(normalize(t, a))
	y, _ := json.Marshal(normalize(t, b))
	return bytes.Equal(x, y)
}

func TestRecordedRepliesDecode(t *testing.T) {
	for _, file := range wireFiles(t) {
		for i, p := range wirePairs(t, file) {
			var r control.Reply
			if err := json.Unmarshal(p[1], &r); err != nil {
				t.Fatalf("%s #%d: %v", file, i, err)
			}
		}
	}
}

func TestRecordedRequestsRoundTrip(t *testing.T) {
	for _, file := range wireFiles(t) {
		for i, p := range wirePairs(t, file) {
			if file == "bad_request.jsonl" && i == 0 {
				continue // numeric pointer args: deliberately not a valid Request
			}
			var q control.Request
			dec := json.NewDecoder(bytes.NewReader(p[0]))
			dec.DisallowUnknownFields()
			if err := dec.Decode(&q); err != nil {
				t.Fatalf("%s #%d: %v", file, i, err)
			}
			out, err := json.Marshal(q)
			if err != nil {
				t.Fatal(err)
			}
			if !jsonEqual(t, out, p[0]) {
				t.Errorf("%s #%d: got %s, want %s", file, i, out, p[0])
			}
		}
	}
}

func TestRecordedRepliesRoundTrip(t *testing.T) {
	for _, file := range wireFiles(t) {
		for i, p := range wirePairs(t, file) {
			var r control.Reply
			if err := json.Unmarshal(p[1], &r); err != nil {
				t.Fatal(err)
			}
			out, err := json.Marshal(r)
			if err != nil {
				t.Fatal(err)
			}
			var back control.Reply
			if err := json.Unmarshal(out, &back); err != nil {
				t.Fatalf("%s #%d: %v", file, i, err)
			}
			if back.ID != r.ID || back.OK != r.OK || back.Done != r.Done || back.ErrorCode != r.ErrorCode ||
				len(back.Shots) != len(r.Shots) || (r.State.Raw != nil && !jsonEqual(t, back.State.Raw, r.State.Raw)) {
				t.Errorf("%s #%d: round trip changed reply", file, i)
			}
		}
	}
}

func reply(t *testing.T, file string, i int) control.Reply {
	t.Helper()
	var r control.Reply
	if err := json.Unmarshal(wirePairs(t, file)[i][1], &r); err != nil {
		t.Fatal(err)
	}
	return r
}

func TestHelloFixture(t *testing.T) {
	h := reply(t, "hello.jsonl", 0).Hello()
	if h.Version != 1 || len(h.Caps) == 0 || len(h.Commands) == 0 {
		t.Fatalf("hello = %+v", h)
	}
	var admin bool
	for _, c := range h.Commands {
		if c.Name == "" || c.Kind == "" {
			t.Fatalf("incomplete command %+v", c)
		}
		if c.Kind == control.KindAdmin {
			admin = true
		}
	}
	if !admin {
		t.Error("no admin command in catalogue")
	}
}

func TestStateFixture(t *testing.T) {
	r := reply(t, "state.jsonl", 0)
	if !r.OK || r.Done != control.Committed || r.Err() != nil {
		t.Fatalf("reply = %+v", r)
	}
	s := r.State
	if s.Output != "HEADLESS-1" || len(s.Outputs) != 1 || len(s.Workspaces) != 1 || s.StashScope != "workspace" {
		t.Fatalf("state = %+v", s)
	}
	if s.Window != nil || s.FocusedID() != 0 {
		t.Error("window should be null")
	}
	if len(s.Raw) == 0 || !json.Valid(s.Raw) {
		t.Error("Raw missing")
	}
	if s.Outputs[0].Name != "HEADLESS-1" || s.Outputs[0].WorkspaceID != s.Workspaces[0].ID || !s.Workspaces[0].Visible {
		t.Errorf("unexpected content: %+v", s)
	}
}

// failedReplies lists the recorded failure replies with what each must decode
// to. The bad_request.jsonl entries answer undecodable requests: the server
// sends id null, which decodes to 0.
func TestRecordedFailureReplies(t *testing.T) {
	tests := []struct {
		name     string
		file     string
		i        int
		id       int64
		done     control.WaitLevel
		code     error
		detail   string
		lateNull bool
	}{
		{"unknown command", "do_unknown.jsonl", 0, 5, control.Committed, control.ErrUnknownCommand, "", true},
		{"no target", "do_target.jsonl", 1, 3, control.Committed, control.ErrNoTarget, "", true},
		{"bad request, id 8 sent", "bad_request.jsonl", 0, 0, "", control.ErrBadRequest, "", true},
		{"bad request, no id sent", "bad_request.jsonl", 1, 0, "", control.ErrBadRequest, "unknown injection kind", true},
		{"timeout", "do_timeout.jsonl", 0, 4, control.Presented, control.ErrTimeout, "", false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r := reply(t, tt.file, tt.i)
			if r.OK || r.ID != tt.id || r.Done != tt.done || r.Detail != tt.detail {
				t.Fatalf("reply = %+v", r)
			}
			if !errors.Is(r.Err(), tt.code) {
				t.Fatalf("err = %v, want %v", r.Err(), tt.code)
			}
			if (r.Late == nil) != tt.lateNull {
				t.Fatalf("late = %#v, want null: %v", r.Late, tt.lateNull)
			}
			if len(r.Diff.Mapped)+len(r.Diff.Unmapped) != 0 || r.Diff.FocusChanged {
				t.Fatalf("diff not empty: %+v", r.Diff)
			}
		})
	}
	t.Run("undecodable request leaves an empty state", func(t *testing.T) {
		r := reply(t, "bad_request.jsonl", 0)
		if r.State.Window != nil || len(r.State.Outputs) != 0 {
			t.Fatalf("state not empty: %+v", r.State)
		}
	})
	t.Run("timeout keeps the partial state", func(t *testing.T) {
		r := reply(t, "do_timeout.jsonl", 0)
		if r.Late == nil || len(r.Late) != 0 {
			t.Fatalf("late = %#v, want []", r.Late)
		}
		if r.State.Output != "HEADLESS-1" || len(r.State.Outputs) == 0 {
			t.Fatalf("partial state lost: %+v", r.State)
		}
	})
}

func TestStateWindowFixture(t *testing.T) {
	// The spawn reply has the window tiled; it was then made floating before
	// state_window.jsonl was recorded.
	tiled := control.Window{
		ID: 1, AppID: "foot", PID: 4124104, Output: "HEADLESS-1", Workspace: 1, WorkspaceID: "63eaba57-1",
		Visible: true, Column: 1, Row: 1, Marks: []string{"fx"},
	}
	floating := tiled
	floating.Floating, floating.Column, floating.Row = true, 0, 0
	floating.Rect = &control.Rect{Width: 1280, Height: 800}
	for _, tt := range []struct {
		file string
		want control.Window
	}{{"do_spawn_window.jsonl", tiled}, {"state_window.jsonl", floating}} {
		s := reply(t, tt.file, 0).State
		if s.Window == nil || s.FocusedID() != 1 || len(s.Windows) != 1 || len(s.Workspaces) != 2 {
			t.Fatalf("%s: state = %+v", tt.file, s)
		}
		want := tt.want
		if !reflect.DeepEqual(*s.Window, want) || !reflect.DeepEqual(s.Windows[0], want) {
			t.Errorf("window = %+v, want %+v", *s.Window, want)
		}
		if s.Workspaces[0].Focused != 1 || s.Workspaces[1].Focused != 0 || s.Workspaces[1].Visible {
			t.Errorf("workspaces = %+v", s.Workspaces)
		}
	}
}

func TestDiffFixture(t *testing.T) {
	r := reply(t, "do_spawn_window.jsonl", 0)
	want := control.Diff{Mapped: []uint64{1}, FocusFrom: 0, FocusTo: 1, FocusChanged: true}
	if !reflect.DeepEqual(r.Diff, want) {
		t.Fatalf("diff = %+v, want %+v", r.Diff, want)
	}
	// focus_from is 0 yet present: it must survive re-encoding.
	b, err := json.Marshal(r.Diff)
	if err != nil || string(b) != `{"mapped":[1],"focus_from":0,"focus_to":1,"focus_changed":true}` {
		t.Fatalf("diff JSON = %s (%v)", b, err)
	}
	if b, _ := json.Marshal(reply(t, "do_settled.jsonl", 0).Diff); string(b) != `{}` {
		t.Fatalf("empty diff JSON = %s", b)
	}
	if r.Late != nil || !r.OK || r.Done != control.Settled {
		t.Fatalf("reply = %+v", r)
	}
}

func TestShotFixtures(t *testing.T) {
	r := reply(t, "shot.jsonl", 0)
	if len(r.Shots) != 1 {
		t.Fatalf("shots = %d", len(r.Shots))
	}
	for _, s := range r.Shots {
		if s.Output == "" || s.Path == "" || s.Seq == 0 || !bytes.HasPrefix(s.PNG, []byte("\x89PNG")) {
			t.Errorf("shot = %+v", s)
		}
	}
	p := reply(t, "do_piggyback_shot.jsonl", 0)
	if len(p.Shots) != 1 || len(p.Shots[0].PNG) != 0 || p.Shots[0].Output != "HEADLESS-1" {
		t.Fatalf("piggyback = %+v", p.Shots)
	}
}

func TestRequestShotForms(t *testing.T) {
	for _, tt := range []struct {
		shot any
		want string
	}{
		{[]string{"HEADLESS-1"}, `{"op":"do","shot":["HEADLESS-1"]}`},
		{true, `{"op":"do","shot":true}`},
		{nil, `{"op":"do"}`},
	} {
		b, err := json.Marshal(control.Request{Op: control.OpDo, Shot: tt.shot})
		if err != nil || string(b) != tt.want {
			t.Errorf("got %s (%v), want %s", b, err, tt.want)
		}
	}
}

func TestStateIgnoresUnknownFields(t *testing.T) {
	var s control.State
	in := `{"output":"X","future":{"a":1},"window":{"id":4,"app_id":"foot","new":true},"windows":[]}`
	if err := json.Unmarshal([]byte(in), &s); err != nil {
		t.Fatal(err)
	}
	if s.FocusedID() != 4 || s.Window.AppID != "foot" || string(s.Raw) != in {
		t.Fatalf("state = %+v", s)
	}
	out, _ := json.Marshal(s)
	if string(out) != in {
		t.Fatalf("marshal lost fields: %s", out)
	}
}

func TestHelloTagsVirtualInput(t *testing.T) {
	for _, tc := range []struct {
		name   string
		events []string
		want   bool
	}{
		{"older server", nil, false},
		{"empty", []string{}, false},
		{"plain input only", []string{"state", "input"}, false},
		{"similar token", []string{"input-virtual-other"}, false},
		{"tagged input", []string{"state", "input", "input-virtual"}, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := control.Hello{Events: tc.events}
			if got := h.TagsVirtualInput(); got != tc.want {
				t.Fatalf("TagsVirtualInput() = %t, want %t", got, tc.want)
			}
		})
	}
}

func TestHelloEvents(t *testing.T) {
	for _, tt := range []struct {
		name, line string
		want       []string
	}{
		{"older server", `{"id":1,"ok":true,"v":1}`, nil},
		{"no subscriptions", `{"id":1,"ok":true,"v":1,"events":[]}`, []string{}},
		{"listed", `{"id":1,"ok":true,"v":1,"events":["state","locked","end","input"]}`, []string{"state", "locked", "end", "input"}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			var rep control.Reply
			if err := json.Unmarshal([]byte(tt.line), &rep); err != nil {
				t.Fatal(err)
			}
			h := rep.Hello()
			if !reflect.DeepEqual(h.Events, tt.want) {
				t.Fatalf("Events = %#v, want %#v", h.Events, tt.want)
			}
			out, err := json.Marshal(rep)
			if err != nil {
				t.Fatal(err)
			}
			var back control.Reply
			if err := json.Unmarshal(out, &back); err != nil || !reflect.DeepEqual(back.Events, tt.want) {
				t.Fatalf("re-encoded %s: Events = %#v (%v), want %#v", out, back.Events, err, tt.want)
			}
			if len(h.Events) > 0 {
				h.Events[0] = "changed"
				if rep.Events[0] != tt.want[0] {
					t.Error("Reply.Hello shares Events with the reply")
				}
			}
		})
	}

	t.Run("client copy", func(t *testing.T) {
		tr := controlmocks.NewMockTransport(t)
		d := controlmocks.NewMockDialer(t)
		d.EXPECT().Dial(mock.Anything, mock.Anything).Return(tr, nil).Once()
		tr.EXPECT().RoundTrip(mock.Anything, control.Request{Op: control.OpHello}).
			Return(control.Reply{OK: true, V: 1, Events: []string{"state", "input"}}, nil).Once()
		c, err := control.Dial(context.Background(), d, "demo", control.WithRuntimeDir(runtimeDir(t, "demo")))
		if err != nil {
			t.Fatal(err)
		}
		h := c.Hello()
		h.Events[1] = "changed"
		if got := c.Hello().Events; !reflect.DeepEqual(got, []string{"state", "input"}) {
			t.Fatalf("Client.Hello shares Events: %v", got)
		}
	})
}

func TestStateGeometry(t *testing.T) {
	const fixture = `{"outputs":[{"name":"DP-1","x":-1600,"y":120,"width":1600,"height":900,"scale":1.25}],"windows":[{"id":42,"floating":true,"rect":{"x":15.5,"y":24.25,"width":640.75,"height":480.5}},{"id":9,"fullscreen":true},{"id":7}],"workspaces":[{"overflow":"cascade","cover":9,"columns":[{"x":-10.5,"y":4.25,"width":700.5,"height":880.75,"tabbed":true,"active":1,"windows":[{"id":7,"x":-9.5,"y":28.25,"width":698.5,"height":856.75}]}],"future":true}]}`
	var s control.State
	if err := json.Unmarshal([]byte(fixture), &s); err != nil {
		t.Fatal(err)
	}
	if want := []control.Output{{Name: "DP-1", X: -1600, Y: 120, Width: 1600, Height: 900, Scale: 1.25}}; !reflect.DeepEqual(s.Outputs, want) {
		t.Errorf("outputs = %+v, want %+v", s.Outputs, want)
	}
	wantWindows := []control.Window{
		{ID: 42, Floating: true, Rect: &control.Rect{X: 15.5, Y: 24.25, Width: 640.75, Height: 480.5}},
		{ID: 9, Fullscreen: true},
		{ID: 7},
	}
	if !reflect.DeepEqual(s.Windows, wantWindows) {
		t.Errorf("windows = %+v, want %+v", s.Windows, wantWindows)
	}
	wantWorkspaces := []control.Workspace{{Overflow: "cascade", Cover: 9, Columns: []control.Column{{
		X: -10.5, Y: 4.25, Width: 700.5, Height: 880.75, Tabbed: true, Active: 1,
		Windows: []control.Tile{{ID: 7, X: -9.5, Y: 28.25, Width: 698.5, Height: 856.75}},
	}}}}
	if !reflect.DeepEqual(s.Workspaces, wantWorkspaces) {
		t.Errorf("workspaces = %+v, want %+v", s.Workspaces, wantWorkspaces)
	}
	if string(s.Raw) != fixture {
		t.Fatalf("Raw changed: %s", s.Raw)
	}
	out, err := json.Marshal(s)
	if err != nil || string(out) != fixture {
		t.Fatalf("round trip = %s (%v), want original fixture", out, err)
	}
}
