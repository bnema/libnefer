package control_test

import (
	"encoding/json"
	"strings"
	"testing"

	"bnema.dev/libnefer/control"
)

func TestChangesUnmarshal(t *testing.T) {
	all := control.ChangeFocus | control.ChangeWindow | control.ChangeWorkspace | control.ChangeGeometry | control.ChangeOther
	ok := []struct {
		in   string
		want control.Changes
	}{
		{`null`, 0},
		{`[]`, 0},
		{`["focus","window"]`, control.ChangeFocus | control.ChangeWindow},
		{`["focus","window","workspace","geometry","other"]`, all},
		{" [ \n\"focus\" ,\t\"geometry\"\r\n] ", control.ChangeFocus | control.ChangeGeometry},
		{`["sparkles"]`, control.ChangeOther},
		{`["focus","sparkles"]`, control.ChangeFocus | control.ChangeOther},
	}
	for _, c := range ok {
		got := control.Changes(0xff)
		if err := got.UnmarshalJSON([]byte(c.in)); err != nil || got != c.want {
			t.Errorf("%q: got %v, %v; want %v", c.in, got, err, c.want)
		}
	}
	for _, in := range []string{`"focus"`, `[1]`, `["fo\"cus"]`, `[`, `{}`, ``, `["a",]`, `["a" "b"]`, `["a"] x`, `nul`, `["a`} {
		got := control.ChangeFocus
		if err := got.UnmarshalJSON([]byte(in)); err == nil {
			t.Errorf("%q: want error", in)
		} else if got != control.ChangeFocus {
			t.Errorf("%q: value modified on error", in)
		}
	}
}

func TestChangesMarshalAndString(t *testing.T) {
	cases := []struct {
		c    control.Changes
		json string
		str  string
	}{
		{0, `[]`, ``},
		{control.ChangeWindow | control.ChangeFocus, `["focus","window"]`, `focus,window`},
		{control.ChangeOther | control.ChangeWorkspace | control.ChangeGeometry, `["workspace","geometry","other"]`, `workspace,geometry,other`},
	}
	for _, c := range cases {
		b, err := json.Marshal(c.c)
		if err != nil || string(b) != c.json {
			t.Errorf("marshal %d: %s, %v", c.c, b, err)
		}
		if c.c.String() != c.str {
			t.Errorf("String %d: %q", c.c, c.c.String())
		}
		var back control.Changes
		if err := json.Unmarshal(b, &back); err != nil || back != c.c {
			t.Errorf("round trip %d: %d, %v", c.c, back, err)
		}
	}
	if !(control.ChangeFocus | control.ChangeWindow).Has(control.ChangeWindow) ||
		control.ChangeFocus.Has(0) || control.ChangeFocus.Has(control.ChangeFocus|control.ChangeWindow) {
		t.Error("Has")
	}
}

func TestChangesUnmarshalAllocs(t *testing.T) {
	var c control.Changes
	b := []byte(`["workspace","geometry"]`)
	if n := testing.AllocsPerRun(100, func() { _ = c.UnmarshalJSON(b) }); n != 0 {
		t.Fatalf("allocs = %v, want 0", n)
	}
	if c != control.ChangeWorkspace|control.ChangeGeometry {
		t.Fatalf("c = %v", c)
	}
}

func TestEventLineShapes(t *testing.T) {
	var l control.EventLine
	dec := func(s string) {
		t.Helper()
		l = control.EventLine{}
		if err := json.Unmarshal([]byte(s), &l); err != nil {
			t.Fatal(err)
		}
	}
	dec(`{"event":"state","rev":3,"reset":true,"state":{"output":"H"}}`)
	if l.Event != "state" || l.Rev != 3 || !l.Reset || l.Prev != 0 || l.Changed != 0 || string(l.State) != `{"output":"H"}` {
		t.Errorf("reset: %+v", l)
	}
	dec(`{"event":"state","rev":9,"prev":4,"changed":["workspace","x"],"state":{}}`)
	if l.Rev != 9 || l.Prev != 4 || l.Reset || l.Changed != control.ChangeWorkspace|control.ChangeOther {
		t.Errorf("state: %+v", l)
	}
	dec(`{"event":"locked"}`)
	if l.Event != "locked" || len(l.State) != 0 {
		t.Errorf("locked: %+v", l)
	}
	dec(`{"event":"end","error":"forbidden"}`)
	if l.Event != "end" || l.Error != "forbidden" {
		t.Errorf("end: %+v", l)
	}
}

func TestReplyRev(t *testing.T) {
	var r control.Reply
	if err := json.Unmarshal([]byte(`{"id":1,"ok":true,"rev":7}`), &r); err != nil || r.Rev != 7 {
		t.Fatalf("rev = %d, %v", r.Rev, err)
	}
	b, err := json.Marshal(control.Reply{})
	if err != nil || strings.Contains(string(b), `"rev"`) {
		t.Fatalf("marshal: %s, %v", b, err)
	}
}
