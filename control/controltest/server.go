package controltest

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"bnema.dev/libnefer/control"
)

// Handler computes the reply to one request. The server sets the reply ID.
type Handler func(control.Request) control.Reply

// Behavior makes the server misbehave for matching requests.
type Behavior struct {
	// Delay waits before answering.
	Delay time.Duration
	// WrongID answers with an ID that does not match the request.
	WrongID bool
	// Garbage answers with a line that is not JSON.
	Garbage bool
	// Silent never answers.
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
}

// NewServer starts a server for session id. It is closed when the test ends.
func NewServer(t testing.TB, id string, opts ...Option) *Server {
	t.Helper()
	sid, err := control.ParseSessionID(id)
	if err != nil {
		t.Fatalf("controltest: %v", err)
	}
	s := &Server{
		t:         t,
		done:      make(chan struct{}),
		handlers:  map[string]Handler{control.OpHello: defaultHello},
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
// "shot"), replacing any earlier handler or replay for it.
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

// Requests returns the requests received so far, in order.
func (s *Server) Requests() []control.Request {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]control.Request(nil), s.reqs...)
}

// RawRequests returns the request lines exactly as received.
func (s *Server) RawRequests() [][]byte {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([][]byte(nil), s.raw...)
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
		line = bytes.TrimRight(line, "\r\n")
		var req control.Request
		if err := json.Unmarshal(line, &req); err != nil {
			s.record(line, control.Request{})
			if !s.write(conn, []byte(`{"id":null,"ok":false,"done":"","diff":{},"late":null,"error":"bad-request"}`)) {
				return
			}
			continue
		}
		s.record(line, req)
		if !s.answer(conn, req) {
			return
		}
	}
}

func (s *Server) record(line []byte, req control.Request) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.raw = append(s.raw, bytes.Clone(line))
	s.reqs = append(s.reqs, req)
}

// answer writes the reply for req, honoring behaviors. It reports whether the
// connection should stay open.
func (s *Server) answer(conn net.Conn, req control.Request) bool {
	s.mu.Lock()
	b, ok := s.behaviors[req.Op]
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
		<-s.done
		return false
	}
	if b.Garbage {
		return s.write(conn, []byte("this is not json"))
	}
	out := s.reply(req)
	if b.WrongID {
		out = withID(out, req.ID+1000, false)
	}
	return s.write(conn, out)
}

func (s *Server) write(conn net.Conn, line []byte) bool {
	_, err := conn.Write(append(bytes.Clone(line), '\n'))
	return err == nil
}

// reply builds the reply line for req: a handler, else a replay, else a
// bad-request failure naming the missing script.
func (s *Server) reply(req control.Request) []byte {
	s.mu.Lock()
	h := s.handlers[req.Op]
	rp := s.findReplay(req)
	s.mu.Unlock()
	switch {
	case h != nil:
		rep := h(req)
		rep.ID = req.ID
		b, err := json.Marshal(rep)
		if err != nil {
			return []byte(`{"id":null,"ok":false,"error":"bad-request","detail":"controltest: cannot encode reply"}`)
		}
		return b
	case rp != nil:
		return withID(rp, req.ID, true)
	}
	rep := control.Reply{ID: req.ID, ErrorCode: "bad-request",
		Detail: fmt.Sprintf("controltest: no script for op %q", req.Op), Done: ""}
	b, _ := json.Marshal(rep)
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
