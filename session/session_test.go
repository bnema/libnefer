//go:build unix

package session

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"bnema.dev/libnefer/control"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestChildEnv(t *testing.T) {
	base := []string{"PATH=/usr/bin", "WAYLAND_DISPLAY=w", "DISPLAY=:0", "NEFERWL_STATE=x",
		"DBUS_SESSION_BUS_ADDRESS=b", "HOME=/home/u", "XDG_RUNTIME_DIR=/run/user/1",
		"XDG_DATA_HOME=/d", "XDG_STATE_HOME=/s", "XDG_CONFIG_HOME=/c", "XDG_CACHE_HOME=/k"}
	env := childEnv(base, "/tmp/r")
	assert.Contains(t, env, "PATH=/usr/bin")
	for _, bad := range []string{"WAYLAND_DISPLAY=w", "DISPLAY=:0", "NEFERWL_STATE=x", "DBUS_SESSION_BUS_ADDRESS=b", "HOME=/home/u", "XDG_RUNTIME_DIR=/run/user/1", "XDG_DATA_HOME=/d", "XDG_STATE_HOME=/s", "XDG_CONFIG_HOME=/c", "XDG_CACHE_HOME=/k"} {
		assert.NotContains(t, env, bad)
	}
	for _, want := range []string{"XDG_RUNTIME_DIR=/tmp/r/rt", "XDG_STATE_HOME=/tmp/r/state",
		"XDG_CONFIG_HOME=/tmp/r/config", "XDG_CACHE_HOME=/tmp/r/cache", "XDG_DATA_HOME=/tmp/r/data", "HOME=/tmp/r/home"} {
		assert.Contains(t, env, want)
	}
}

func TestNewID(t *testing.T) {
	id, err := newID()
	require.NoError(t, err)
	assert.Len(t, id, 12)
	_, err = control.ParseSessionID(id)
	assert.NoError(t, err)
}

func TestParseReady(t *testing.T) {
	rt := "/tmp/r/rt"
	good := control.SocketPath(rt, "nvh-aaaaaaaa")
	line := func(id, wayland, ctl string) []byte {
		return []byte(fmt.Sprintf(`{"id":%q,"wayland":%q,"control":%q,"display":""}`+"\n", id, wayland, ctl))
	}
	got, err := parseReady(line("nvh-aaaaaaaa", "wayland-3", good), "nvh-aaaaaaaa", rt)
	require.NoError(t, err)
	assert.Equal(t, good, got.Control)
	assert.Equal(t, "wayland-3", got.Wayland)
	for name, out := range map[string][]byte{
		"other id":       line("other", "wayland-3", good),
		"other control":  line("nvh-aaaaaaaa", "wayland-3", "/x/control.sock"),
		"no wayland":     []byte(`{"id":"nvh-aaaaaaaa","control":"` + good + `"}`),
		"wayland path":   line("nvh-aaaaaaaa", "/run/wayland-3", good),
		"wayland dotdot": line("nvh-aaaaaaaa", "..", good),
		"not json":       []byte(`nope`),
	} {
		_, err := parseReady(out, "nvh-aaaaaaaa", rt)
		assert.Error(t, err, name)
	}
}

func TestResolveBin(t *testing.T) {
	t.Setenv("NEFERWL_BIN", "/opt/neferwl-test")
	b, err := ResolveBin()
	require.NoError(t, err)
	assert.Equal(t, "/opt/neferwl-test", b)
}

func TestCloseReportsErrorsAndRemovesOnlyOwnedRoot(t *testing.T) {
	root := t.TempDir()
	other := t.TempDir()
	const id = "nvh-aaaaaaaa"
	rt := filepath.Join(root, "rt")
	dir := filepath.Join(rt, "neferwl", "sessions", id)
	require.NoError(t, os.MkdirAll(dir, 0o700))
	s := &Session{ID: id, Root: root, RuntimeDir: rt, ownedID: id, ownedRoot: root, bin: "/bin/false"}
	s.Root = other
	s.RuntimeDir = other
	s.ID = "nvh-bbbbbbbb"

	err := s.Close()
	require.Error(t, err)
	var exitErr *exec.ExitError
	assert.ErrorAs(t, err, &exitErr)
	assert.ErrorContains(t, err, "session rm")
	assert.ErrorContains(t, err, fmt.Sprintf("session dir %s still exists", dir))
	assert.NoDirExists(t, root)
	assert.DirExists(t, other)
	assert.Same(t, err, s.Close())
}

func TestCloseRejectsUninitializedSession(t *testing.T) {
	assert.ErrorContains(t, (&Session{}).Close(), "created by Start")
	root := t.TempDir()
	bin := filepath.Join(root, "neferwl")
	marker := filepath.Join(root, "called")
	require.NoError(t, os.WriteFile(bin, []byte("#!/bin/sh\ntouch \"$MARKER\"\n"), 0o700))
	s := &Session{Root: root, bin: bin, env: []string{"MARKER=" + marker, "PATH=/bin:/usr/bin"}}
	assert.ErrorContains(t, s.Close(), "created by Start")
	assert.DirExists(t, root)
	assert.NoFileExists(t, marker)
}

func TestPIDRejectsInvalid(t *testing.T) {
	for _, pid := range []int{0, 1, -3} {
		dir := t.TempDir()
		bin := filepath.Join(dir, "fake")
		out := fmt.Sprintf(`[{"id":"nvh-aaaaaaaa","pid":%d}]`, pid)
		require.NoError(t, os.WriteFile(bin, []byte("#!/bin/sh\necho '"+out+"'\n"), 0o700))
		s := &Session{ID: "nvh-aaaaaaaa", bin: bin}
		_, err := s.PID(context.Background())
		require.Error(t, err)
		assert.Contains(t, err.Error(), "invalid pid")
	}
}
