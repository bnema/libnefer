package control_test

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"bnema.dev/libnefer/control"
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
	if s.Output != "HEADLESS-1" || len(s.Outputs) != 2 || len(s.Workspaces) != 3 {
		t.Fatalf("state = %+v", s)
	}
	if s.Window != nil || s.FocusedID() != 0 {
		t.Error("window should be null")
	}
	if len(s.Raw) == 0 || !json.Valid(s.Raw) {
		t.Error("Raw missing")
	}
	if s.Outputs[0].Name != "tv" || s.Workspaces[2].Name != "presentation" {
		t.Errorf("unexpected content: %+v", s)
	}
}

func TestFailedReplyShape(t *testing.T) {
	r := reply(t, "do_unknown.jsonl", 0)
	if r.OK || r.ID != 5 || r.Done != control.Committed || r.Late != nil {
		t.Fatalf("reply = %+v", r)
	}
	if err := r.Err(); !errors.Is(err, control.ErrUnknownCommand) {
		t.Fatalf("err = %v", err)
	}
}

func TestBadRequestNullID(t *testing.T) {
	r := reply(t, "bad_request.jsonl", 0)
	if r.ID != 0 || r.OK || r.Detail != "unknown injection kind" {
		t.Fatalf("reply = %+v", r)
	}
	if err := r.Err(); !errors.Is(err, control.ErrBadRequest) {
		t.Fatalf("err = %v", err)
	}
}

func TestTimeoutReplyKeepsPartialState(t *testing.T) {
	r := reply(t, "do_timeout.jsonl", 0)
	if r.OK || r.Done != control.Presented || r.Late == nil || len(r.Late) != 0 {
		t.Fatalf("reply = %+v", r)
	}
	if !errors.Is(r.Err(), control.ErrTimeout) {
		t.Fatalf("err = %v", r.Err())
	}
	if r.State.Output != "HEADLESS-1" || len(r.State.Outputs) == 0 {
		t.Fatalf("partial state lost: %+v", r.State)
	}
}

func TestShotFixtures(t *testing.T) {
	r := reply(t, "shot.jsonl", 0)
	if len(r.Shots) != 2 {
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
