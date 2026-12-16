package headless

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"

	"bnema.dev/libnefer/control"
	"bnema.dev/libnefer/control/unixsock"
)

// Options configures Start.
type Options struct {
	Bin  string        // neferwl binary; "" means ResolveBin()
	Size string        // default "800x600"
	TTL  time.Duration // default 2m; backstop if the process dies before Close
}

// Session is an isolated NeferWL session.
type Session struct {
	ID, Root, RuntimeDir, Control string

	bin      string
	env      []string
	once     sync.Once
	closeErr error
}

// ResolveBin returns $NEFERWL_BIN if set, else neferwl found in PATH.
func ResolveBin() (string, error) {
	if b := os.Getenv("NEFERWL_BIN"); b != "" {
		return b, nil
	}
	return exec.LookPath("neferwl")
}

func childEnv(base []string, root string) []string {
	out := make([]string, 0, len(base)+6)
	for _, kv := range base {
		k, _, _ := strings.Cut(kv, "=")
		switch {
		case strings.HasPrefix(k, "WAYLAND_"), strings.HasPrefix(k, "NEFERWL_"),
			k == "DISPLAY", k == "DBUS_SESSION_BUS_ADDRESS",
			k == "HOME", k == "XDG_RUNTIME_DIR", k == "XDG_STATE_HOME",
			k == "XDG_CONFIG_HOME", k == "XDG_CACHE_HOME", k == "XDG_DATA_HOME":
			continue
		}
		out = append(out, kv)
	}
	return append(out,
		"XDG_RUNTIME_DIR="+filepath.Join(root, "rt"),
		"XDG_STATE_HOME="+filepath.Join(root, "state"),
		"XDG_CONFIG_HOME="+filepath.Join(root, "config"),
		"XDG_CACHE_HOME="+filepath.Join(root, "cache"),
		"XDG_DATA_HOME="+filepath.Join(root, "data"),
		"HOME="+filepath.Join(root, "home"),
	)
}

func newID() (string, error) {
	var b [4]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", err
	}
	return "nvh-" + hex.EncodeToString(b[:]), nil
}

func parseReady(out []byte, id, rt string) (string, error) {
	var r struct {
		ID      string `json:"id"`
		Control string `json:"control"`
	}
	if err := json.Unmarshal(bytes.TrimSpace(out), &r); err != nil {
		return "", fmt.Errorf("headless: bad ready line %q: %w", out, err)
	}
	if r.ID != id {
		return "", fmt.Errorf("headless: ready id %q, want %q", r.ID, id)
	}
	want := control.SocketPath(rt, control.SessionID(id))
	if r.Control != want {
		return "", fmt.Errorf("headless: control %q, want %q", r.Control, want)
	}
	return r.Control, nil
}

// Start creates a session through `neferwl session new`.
func Start(ctx context.Context, o Options) (*Session, error) {
	bin := o.Bin
	if bin == "" {
		var err error
		if bin, err = ResolveBin(); err != nil {
			return nil, fmt.Errorf("headless: neferwl not found: %w", err)
		}
	}
	if o.Size == "" {
		o.Size = "800x600"
	}
	if o.TTL <= 0 {
		o.TTL = 2 * time.Minute
	}
	root, err := os.MkdirTemp("/tmp", "nvh-")
	if err != nil {
		return nil, err
	}
	fail := func(err error) (*Session, error) {
		_ = os.RemoveAll(root)
		return nil, err
	}
	for _, d := range []string{"rt", "state", "config", "cache", "data", "home"} {
		if err := os.Mkdir(filepath.Join(root, d), 0o700); err != nil {
			return fail(err)
		}
	}
	conf := filepath.Join(root, "config.conf")
	if err := os.WriteFile(conf, []byte("animations = off\n"), 0o600); err != nil {
		return fail(err)
	}
	id, err := newID()
	if err != nil {
		return fail(err)
	}
	if _, err := control.ParseSessionID(id); err != nil {
		return fail(err)
	}
	s := &Session{
		ID:         id,
		Root:       root,
		RuntimeDir: filepath.Join(root, "rt"),
		bin:        bin,
		env:        childEnv(os.Environ(), root),
	}
	cmd := exec.CommandContext(ctx, bin, "session", "new", "--id", id,
		"--size", o.Size, "--ttl", o.TTL.String(), "--config", conf,
		"--", "--no-terminal", "--no-xwayland")
	cmd.Env = s.env
	cmd.Cancel = func() error { return cmd.Process.Signal(syscall.SIGTERM) }
	cmd.WaitDelay = 5 * time.Second
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err == nil {
		s.Control, err = parseReady(out, id, s.RuntimeDir)
	} else {
		err = fmt.Errorf("headless: session new: %w: %s", err, strings.TrimSpace(stderr.String()))
	}
	if err != nil {
		_ = s.Close()
		return nil, err
	}
	return s, nil
}

// Dial connects a control client to the session.
func (s *Session) Dial(ctx context.Context) (*control.Client, error) {
	return unixsock.Dial(ctx, s.ID, control.WithRuntimeDir(s.RuntimeDir))
}

// PID returns the compositor PID from `session ls --json`.
func (s *Session) PID(ctx context.Context) (int, error) {
	cmd := exec.CommandContext(ctx, s.bin, "session", "ls", "--json")
	cmd.Env = s.env
	out, err := cmd.Output()
	if err != nil {
		return 0, fmt.Errorf("headless: session ls: %w", err)
	}
	var list []struct {
		ID  string `json:"id"`
		PID int    `json:"pid"`
	}
	if err := json.Unmarshal(out, &list); err != nil {
		return 0, fmt.Errorf("headless: session ls output: %w", err)
	}
	for _, e := range list {
		if e.ID == s.ID {
			if e.PID <= 1 {
				return 0, fmt.Errorf("headless: session %s has invalid pid %d", s.ID, e.PID)
			}
			return e.PID, nil
		}
	}
	return 0, fmt.Errorf("headless: session %s not listed", s.ID)
}

// Close removes the session and its root. It is idempotent.
func (s *Session) Close() error {
	s.once.Do(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		var errs []error
		cmd := exec.CommandContext(ctx, s.bin, "session", "rm", "-timeout", "10s", s.ID)
		cmd.Env = s.env
		var stderr bytes.Buffer
		cmd.Stderr = &stderr
		if err := cmd.Run(); err != nil {
			var ee *exec.ExitError
			if !(errors.As(err, &ee) && ee.ExitCode() == 1 && strings.Contains(stderr.String(), "is not live")) {
				errs = append(errs, fmt.Errorf("headless: session rm: %w: %s", err, strings.TrimSpace(stderr.String())))
			}
		}
		dir := filepath.Dir(s.Control)
		if s.Control == "" {
			dir = filepath.Join(s.RuntimeDir, "neferwl", "sessions", s.ID)
		}
		if _, err := os.Stat(dir); err == nil {
			errs = append(errs, fmt.Errorf("headless: session dir %s still exists", dir))
		}
		if err := os.RemoveAll(s.Root); err != nil {
			errs = append(errs, err)
		}
		if len(errs) > 0 {
			s.closeErr = errs[0]
		}
	})
	return s.closeErr
}
