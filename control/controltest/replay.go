package controltest

import (
	"bufio"
	"bytes"
	"encoding/json"
	"os"

	"bnema.dev/libnefer/control"
)

// recordedRequest is the part of a recorded request used for matching. It is
// decoded loosely because recordings include requests the server rejected
// (for example numeric pointer args), which control.Request cannot hold.
type recordedRequest struct {
	Op     string          `json:"op"`
	Action string          `json:"action"`
	What   string          `json:"what"`
	Kind   string          `json:"kind"`
	Cmd    string          `json:"cmd"`
	Target string          `json:"target"`
	Args   json.RawMessage `json:"args"`
	Until  json.RawMessage `json:"until"`
	Shot   json.RawMessage `json:"shot"`
}

// replay is one recorded reply line with the request it answered.
type replay struct {
	req  recordedRequest
	line []byte
}

func (r replay) failed() bool {
	var f struct {
		OK bool `json:"ok"`
	}
	return json.Unmarshal(r.line, &f) == nil && !f.OK
}

// Replay loads recorded wire files: alternating request and reply lines, as
// in control/testdata/wire/*.jsonl. A request is answered with the recorded
// reply line for the same op, action, target, kind, cmd, args and what (and the same
// presence of until and shot), falling back to a looser match over successful
// recordings and finally to the first successful recording for the op. The reply's id is replaced by the request's.
// When several recordings answer the same request, the first one loaded wins.
// A Handler registered with Handle takes precedence, except for hello,
// where a replay overrides the built-in default.
func (s *Server) Replay(paths ...string) {
	s.t.Helper()
	for _, p := range paths {
		pairs, err := readWire(p)
		if err != nil {
			s.t.Fatalf("controltest: replay %s: %v", p, err)
		}
		s.mu.Lock()
		s.replays = append(s.replays, pairs...)
		if _, isDefault := s.handlers[control.OpHello]; isDefault {
			for _, r := range pairs {
				if r.req.Op == control.OpHello {
					delete(s.handlers, control.OpHello)
				}
			}
		}
		s.mu.Unlock()
	}
}

func readWire(path string) ([]replay, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	sc.Buffer(nil, 1<<24)
	var lines [][]byte
	for sc.Scan() {
		if l := bytes.TrimSpace(sc.Bytes()); len(l) > 0 {
			lines = append(lines, bytes.Clone(l))
		}
	}
	if err := sc.Err(); err != nil {
		return nil, err
	}
	if len(lines)%2 != 0 {
		return nil, errOddLines
	}
	var out []replay
	for i := 0; i < len(lines); i += 2 {
		var req recordedRequest
		if err := json.Unmarshal(lines[i], &req); err != nil {
			return nil, err
		}
		out = append(out, replay{req: req, line: lines[i+1]})
	}
	return out, nil
}

// findReplay must be called with s.mu held.
func (s *Server) findReplay(req control.Request) []byte {
	match := func(strict bool) []byte {
		for _, r := range s.replays {
			q := r.req
			if q.Op != req.Op {
				continue
			}
			if strict {
				args, _ := json.Marshal(req.Args)
				if q.Action != req.Action || q.Kind != req.Kind || q.Cmd != req.Cmd || q.What != req.What || q.Target != req.Target ||
					(len(q.Until) > 0) != (req.Until != "") || (len(q.Shot) > 0) != (req.Shot != nil) ||
					(len(q.Args) > 0 && !sameJSON(q.Args, args)) {
					continue
				}
			} else if q.Action != req.Action || q.Kind != req.Kind || q.Cmd != req.Cmd || r.failed() {
				continue
			}
			return r.line
		}
		return nil
	}
	if l := match(true); l != nil {
		return l
	}
	if l := match(false); l != nil {
		return l
	}
	// Last resort: the first successful recording for the op.
	for _, r := range s.replays {
		if r.req.Op == req.Op && !r.failed() {
			return r.line
		}
	}
	return nil
}

func sameJSON(a, b []byte) bool {
	var x, y any
	if json.Unmarshal(a, &x) != nil || json.Unmarshal(b, &y) != nil {
		return false
	}
	xa, _ := json.Marshal(x)
	ya, _ := json.Marshal(y)
	return bytes.Equal(xa, ya)
}
