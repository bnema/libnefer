package controltest

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"testing"
	"time"

	"bnema.dev/libnefer/control"
)

// Handler computes the reply to one request. The server sets the reply ID.
//
// A handler runs on the goroutine serving its connection, with no server lock
// held, so handlers for different connections may run at the same time and
// must be safe for that. It should return promptly. It must not call Close:
// Close waits for every connection goroutine, including the one running the
// handler, and would deadlock. It receives its own copy of the request.
type Handler func(control.Request) control.Reply

// Behavior makes the server misbehave for matching requests.
type Behavior struct {
	// Delay waits before answering.
	Delay time.Duration
	// WrongID answers with an ID that does not match the request.
	WrongID bool
	// Garbage answers with a line that is not JSON.
	Garbage bool
	// Silent never answers: the connection stays open and unanswered, and
	// further input on it is discarded, until the peer closes it or the
	// server closes.
	Silent bool
}

// Option configures NewServer.
type Option func(*Server)

// WithBehavior applies b to requests with the given op; an empty op applies
// to every request. Replacing a behavior for the same op is allowed.
func WithBehavior(op string, b Behavior) Option {
	return func(s *Server) { s.behaviors[op] = b }
}

// WithRuntimeDir places the socket under dir instead of a fresh temp dir, so
// several servers can share one runtime directory. The directory must be
// short enough for a unix socket path.
func WithRuntimeDir(dir string) Option {
	return func(s *Server) { s.runtimeDir = dir }
}

// Server is a fake NeferWL control socket for one session.
type Server struct {
	t          testing.TB
	runtimeDir string
	path       string
	ln         net.Listener
	done       chan struct{}
	wg         sync.WaitGroup

	mu        sync.Mutex
	handlers  map[string]Handler
	replays   []replay
	behaviors map[string]Behavior
	raw       [][]byte
	reqs      []control.Request
	conns     map[net.Conn]struct{}

	streams    []StreamConn
	streamNext int
}

// NewServer starts a server for session id. It is closed when the test ends.
// Its built-in hello lists no events, like an older server; script OpHello with
// Handle to advertise some.
func NewServer(t testing.TB, id string, opts ...Option) *Server {
	t.Helper()
	sid, err := control.ParseSessionID(id)
	if err != nil {
		t.Fatalf("controltest: %v", err)
	}
	s := &Server{
		t:         t,
		done:      make(chan struct{}),
		handlers:  map[string]Handler{},
		behaviors: map[string]Behavior{},
		conns:     map[net.Conn]struct{}{},
	}
	for _, o := range opts {
		o(s)
	}
	if s.runtimeDir == "" {
		s.runtimeDir = shortTempDir(t, sid)
	}
	s.path = control.SocketPath(s.runtimeDir, sid)
	if err := os.MkdirAll(filepath.Dir(s.path), 0o700); err != nil {
		t.Fatalf("controltest: %v", err)
	}
	ln, err := net.Listen("unix", s.path)
	if err != nil {
		t.Fatalf("controltest: listen: %v", err)
	}
	s.ln = ln
	s.wg.Add(1)
	go s.accept()
	t.Cleanup(s.Close)
	return s
}

// shortTempDir returns a temp dir whose socket path fits in sun_path.
func shortTempDir(t testing.TB, id control.SessionID) string {
	t.Helper()
	const maxPath = 100
	for _, base := range []string{"", "/tmp"} {
		dir, err := os.MkdirTemp(base, "ct")
		if err != nil {
			continue
		}
		if len(control.SocketPath(dir, id)) <= maxPath {
			t.Cleanup(func() { _ = os.RemoveAll(dir) })
			return dir
		}
		_ = os.RemoveAll(dir)
	}
	t.Fatalf("controltest: cannot find a temp dir short enough for a unix socket")
	return ""
}

// RuntimeDir is the directory to pass to control.WithRuntimeDir.
func (s *Server) RuntimeDir() string { return s.runtimeDir }

// SocketPath is the full path of the control socket.
func (s *Server) SocketPath() string { return s.path }

// Handle scripts the reply for an op ("hello", "query", "do", "inject",
// "shot"). A handler always takes precedence over a replayed recording and
// over the built-in hello reply, whatever the order of the calls. Handle
// replaces an earlier handler for the same op.
func (s *Server) Handle(op string, h Handler) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.handlers[op] = h
}

// SetBehavior sets the misbehavior for an op ("" for all requests).
func (s *Server) SetBehavior(op string, b Behavior) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.behaviors[op] = b
}

// Requests returns the requests received so far, in order. The result is a
// deep copy: changing it does not affect the server or later calls. A line
// that did not decode into a control.Request appears with only its Op set
// (when it had one); RawRequests has the line itself.
func (s *Server) Requests() []control.Request {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]control.Request, len(s.reqs))
	for i, r := range s.reqs {
		out[i] = cloneRequest(r)
	}
	return out
}

// RawRequests returns the request lines exactly as received, each a copy.
func (s *Server) RawRequests() [][]byte {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([][]byte, len(s.raw))
	for i, l := range s.raw {
		out[i] = bytes.Clone(l)
	}
	return out
}

func cloneRequest(r control.Request) control.Request {
	r.Args = slices.Clone(r.Args)
	r.Outputs = slices.Clone(r.Outputs)
	r.Shot = cloneAny(r.Shot)
	return r
}

func cloneAny(v any) any {
	switch x := v.(type) {
	case []string:
		return slices.Clone(x)
	case []any:
		out := make([]any, len(x))
		for i := range x {
			out[i] = cloneAny(x[i])
		}
		return out
	case map[string]any:
		out := make(map[string]any, len(x))
		for k, e := range x {
			out[k] = cloneAny(e)
		}
		return out
	default:
		return v
	}
}

// Close stops the server and drops its connections. It is idempotent.
func (s *Server) Close() {
	s.mu.Lock()
	select {
	case <-s.done:
		s.mu.Unlock()
		return
	default:
	}
	close(s.done)
	_ = s.ln.Close()
	for c := range s.conns {
		_ = c.Close()
	}
	s.mu.Unlock()
	s.wg.Wait()
}

func (s *Server) accept() {
	defer s.wg.Done()
	for {
		conn, err := s.ln.Accept()
		if err != nil {
			return
		}
		s.mu.Lock()
		select {
		case <-s.done:
			s.mu.Unlock()
			_ = conn.Close()
			return
		default:
		}
		s.conns[conn] = struct{}{}
		s.wg.Add(1)
		s.mu.Unlock()
		go s.serve(conn)
	}
}

// incoming is one request line as the server saw it.
type incoming struct {
	raw   []byte
	norm  string // canonical JSON without "id"; "" when the line is not a JSON object
	op    string // best-effort op, also for lines that do not decode into a Request
	req   control.Request
	typed bool // the line decoded into a control.Request
}

func parseIncoming(line []byte) incoming {
	in := incoming{raw: bytes.Clone(line)}
	in.norm, in.op = normalizeRequest(line)
	if err := json.Unmarshal(line, &in.req); err == nil {
		in.typed = true
	} else {
		in.req = control.Request{Op: in.op}
	}
	return in
}

// normalizeRequest returns the canonical form of a request line minus its id
// (keys sorted, numbers kept as written), and its op. Both are "" when the
// line is not a JSON object.
func normalizeRequest(line []byte) (norm, op string) {
	dec := json.NewDecoder(bytes.NewReader(line))
	dec.UseNumber()
	var m map[string]any
	if err := dec.Decode(&m); err != nil || m == nil {
		return "", ""
	}
	delete(m, "id")
	b, err := json.Marshal(m)
	if err != nil {
		return "", ""
	}
	op, _ = m["op"].(string)
	return string(b), op
}

func (s *Server) serve(conn net.Conn) {
	defer s.wg.Done()
	defer func() {
		_ = conn.Close()
		s.mu.Lock()
		delete(s.conns, conn)
		s.mu.Unlock()
	}()
	r := bufio.NewReaderSize(conn, 64<<10)
	for {
		line, err := r.ReadBytes('\n')
		if err != nil {
			return
		}
		in := parseIncoming(bytes.TrimRight(line, "\r\n"))
		s.record(in)
		if !s.answer(conn, r, in) {
			return
		}
	}
}

func (s *Server) record(in incoming) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.raw = append(s.raw, bytes.Clone(in.raw))
	s.reqs = append(s.reqs, cloneRequest(in.req))
}

// answer writes the reply for in, honoring behaviors. It reports whether the
// connection should stay open.
func (s *Server) answer(conn net.Conn, r *bufio.Reader, in incoming) bool {
	s.mu.Lock()
	b, ok := s.behaviors[in.op]
	if !ok {
		b = s.behaviors[""]
	}
	s.mu.Unlock()

	if b.Delay > 0 {
		select {
		case <-time.After(b.Delay):
		case <-s.done:
			return false
		}
	}
	if b.Silent {
		// Discard input until the peer closes (or the server closes the
		// connection, which also ends the read).
		for {
			if _, err := r.ReadByte(); err != nil {
				return false
			}
		}
	}
	if b.Garbage {
		return s.write(conn, []byte("this is not json"))
	}
	if in.typed && in.req.Op == control.OpSubscribe && s.hasStreams() {
		return s.serveStream(conn, r, in)
	}
	out := s.reply(in)
	if b.WrongID {
		out = withID(out, in.req.ID+1000, false)
	}
	return s.write(conn, out)
}

func (s *Server) write(conn net.Conn, line []byte) bool {
	_, err := conn.Write(append(bytes.Clone(line), '\n'))
	return err == nil
}

// reply builds the reply line for in. Precedence: an explicit Handle, then a
// replayed recording, then the built-in hello reply. Anything else gets a
// bad-request failure that names the request. A line that did not decode into
// a request is answered like the real server does: by a recording that
// matches its raw form, else by a bad-request with a null id.
func (s *Server) reply(in incoming) []byte {
	s.mu.Lock()
	var h Handler
	if in.typed {
		h = s.handlers[in.req.Op]
	}
	rp := s.findReplay(in)
	s.mu.Unlock()
	switch {
	case h != nil:
		rep := h(cloneRequest(in.req))
		rep.ID = in.req.ID
		b, err := json.Marshal(rep)
		if err != nil {
			return failure(in.req.ID, "controltest: cannot encode handler reply: "+err.Error())
		}
		return b
	case rp != nil && in.typed:
		return withID(rp, in.req.ID, true)
	case rp != nil:
		return rp // the recording answered an undecodable line; keep its id
	case !in.typed:
		return []byte(`{"id":null,"ok":false,"done":"","diff":{},"late":null,"error":"bad-request"}`)
	case in.req.Op == control.OpHello:
		rep := defaultHello(in.req)
		rep.ID = in.req.ID
		b, _ := json.Marshal(rep)
		return b
	}
	return failure(in.req.ID, "controltest: no handler or recording for request "+in.norm)
}

func failure(id int64, detail string) []byte {
	b, _ := json.Marshal(control.Reply{ID: id, ErrorCode: "bad-request", Detail: detail})
	return b
}

// withID returns line with its id set to id. With keepNull, a recorded null
// id (the server's answer to an undecodable request) is left alone.
func withID(line []byte, id int64, keepNull bool) []byte {
	var m map[string]json.RawMessage
	if err := json.Unmarshal(line, &m); err != nil {
		return line
	}
	if v, ok := m["id"]; ok && string(v) == "null" && keepNull {
		return line
	}
	m["id"] = json.RawMessage(fmt.Sprint(id))
	b, err := json.Marshal(m)
	if err != nil {
		return line
	}
	return b
}

func defaultHello(control.Request) control.Reply {
	return control.Reply{
		OK: true, V: 1, Caps: []string{"read", "act", "input", "capture", "admin"},
		Commands: []control.Command{
			{Name: "focus-workspace", Arg: "N", Kind: "action-arg", Caps: []string{"act"}, Summary: "Focus workspace."},
			{Name: "output-add", Arg: "MODE", Kind: "admin", Caps: []string{"admin"}, Summary: "Add an output."},
		},
	}
}
