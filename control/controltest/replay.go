package controltest

import (
	"bufio"
	"bytes"
	"encoding/json"
	"os"
	"strings"
)

// recordedRequest is the part of a recorded request used for loose matching.
// It is decoded leniently because recordings include requests the server
// rejected (for example numeric pointer args), which control.Request cannot
// hold.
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

// replay is one recording: the request line as sent, in canonical form
// without its id, and the reply line the server gave.
type replay struct {
	norm  string
	req   recordedRequest
	line  []byte
	loose bool
}

func (r replay) failed() bool {
	var f struct {
		OK bool `json:"ok"`
	}
	return json.Unmarshal(r.line, &f) == nil && !f.OK
}

// Replay loads recorded wire files: alternating request and reply lines, as
// in control/testdata/wire/*.jsonl. A request is answered with the reply line
// recorded for exactly the same request, ignoring only its id; the reply's id
// is replaced by the request's, except a recorded null id, which is kept. A
// request without an exact recording gets a bad-request failure that names
// it. When several recordings carry the same request, the first one loaded
// wins.
//
// Matching is done on the raw request line, so recordings of requests the
// server could not decode (numeric pointer args, say) replay too.
//
// Precedence: a Handler registered with Handle, then recordings, then the
// built-in hello reply, in whatever order these were set up.
func (s *Server) Replay(paths ...string) { s.load(false, paths) }

// ReplayLoose is Replay with permissive matching as a fallback: a request
// with no exact recording is answered by a successful recording with the same
// op, action, kind and cmd, and failing that by the first successful
// recording for the op. Use it when the exact request does not matter.
func (s *Server) ReplayLoose(paths ...string) { s.load(true, paths) }

func (s *Server) load(loose bool, paths []string) {
	s.t.Helper()
	for _, p := range paths {
		pairs, err := readWire(p, loose)
		if err != nil {
			s.t.Fatalf("controltest: replay %s: %v", p, err)
		}
		s.mu.Lock()
		s.replays = append(s.replays, pairs...)
		s.mu.Unlock()
	}
}

func readWire(path string, loose bool) ([]replay, error) {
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
		return nil, &wireError{"odd number of lines, want request/reply pairs"}
	}
	var out []replay
	for i := 0; i < len(lines); i += 2 {
		norm, _ := normalizeRequest(lines[i])
		if norm == "" {
			return nil, &wireError{"recorded request is not a JSON object: " + string(lines[i])}
		}
		r := replay{norm: norm, line: lines[i+1], loose: loose}
		if err := json.Unmarshal(lines[i], &r.req); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, nil
}

type wireError struct{ msg string }

func (e *wireError) Error() string { return e.msg }

// findReplay returns the recorded reply line for in, or nil. It must be
// called with s.mu held. The line is the server's own: callers must not
// modify it.
func (s *Server) findReplay(in incoming) []byte {
	if in.norm != "" {
		for _, r := range s.replays {
			if r.norm == in.norm {
				return r.line
			}
		}
	}
	req := in.req
	// Permissive matching, only over recordings loaded with ReplayLoose.
	for _, r := range s.replays {
		q := r.req
		if r.loose && !r.failed() && in.typed && q.Op == req.Op &&
			q.Action == req.Action && q.Kind == req.Kind && q.Cmd == req.Cmd &&
			strings.EqualFold(q.Target, req.Target) {
			return r.line
		}
	}
	for _, r := range s.replays {
		if r.loose && !r.failed() && in.typed && r.req.Op == req.Op {
			return r.line
		}
	}
	return nil
}
