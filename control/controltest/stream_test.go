package controltest_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"bnema.dev/libnefer/control/controltest"
)

func TestStreamScriptFixtures(t *testing.T) {
	want := map[string]int{
		"gaps": 1, "locked": 1, "reconnect": 4, "end": 2,
		"protocol": 4, "protocol-loop": 12, "flaky": 1, "forbidden": 1,
	}
	for name, n := range want {
		conns, err := controltest.ReadStreamScript(filepath.Join("..", "testdata", "stream", name+".jsonl"))
		if err != nil {
			t.Errorf("%s: %v", name, err)
			continue
		}
		if len(conns) != n {
			t.Errorf("%s: %d connections, want %d", name, len(conns), n)
		}
	}
}

func TestStreamScriptReconnectShape(t *testing.T) {
	conns, err := controltest.ReadStreamScript(filepath.Join("..", "testdata", "stream", "reconnect.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	var rep struct {
		OK    bool   `json:"ok"`
		Error string `json:"error"`
	}
	if err := json.Unmarshal(conns[1].Reply, &rep); err != nil || rep.OK || rep.Error != "busy" {
		t.Fatalf("reply = %s (%v)", conns[1].Reply, err)
	}
	if conns[1].End != controltest.StreamDrop || len(conns[1].Lines) != 0 {
		t.Fatalf("conn 2 = %+v", conns[1])
	}
	if len(conns[0].Lines) != 2 || conns[3].End != controltest.StreamHold {
		t.Fatalf("conns = %+v", conns)
	}
}

func TestStreamScriptErrors(t *testing.T) {
	cases := map[string]string{
		"json before connect": "{\"id\":1,\"ok\":true}\n",
		"no terminator":       "# connect\n{\"id\":1,\"ok\":true}\n",
		"connect then drop":   "# connect\n# drop\n",
		"nested connect":      "# connect\n{\"id\":1,\"ok\":true}\n# connect\n",
		"stray terminator":    "# hold\n",
	}
	for name, body := range cases {
		p := filepath.Join(t.TempDir(), "s.jsonl")
		if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := controltest.ReadStreamScript(p); err == nil {
			t.Errorf("%s: want error", name)
		}
	}
	p := filepath.Join(t.TempDir(), "ok.jsonl")
	body := "# comment\n\n# connect\n{\"id\":1,\"ok\":true}\n# a note\n{\"event\":\"locked\"}\n# hold\n"
	if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	conns, err := controltest.ReadStreamScript(p)
	if err != nil || len(conns) != 1 || len(conns[0].Lines) != 1 || !strings.Contains(string(conns[0].Lines[0]), "locked") {
		t.Fatalf("%+v, %v", conns, err)
	}
}
