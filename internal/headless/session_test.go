//go:build unix

package headless

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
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
	got, err := parseReady([]byte(`{"id":"nvh-aaaaaaaa","control":"`+good+"\"}\n"), "nvh-aaaaaaaa", rt)
	require.NoError(t, err)
	assert.Equal(t, good, got)
	_, err = parseReady([]byte(`{"id":"other","control":"`+good+`"}`), "nvh-aaaaaaaa", rt)
	assert.Error(t, err)
	_, err = parseReady([]byte(`{"id":"nvh-aaaaaaaa","control":"/x/control.sock"}`), "nvh-aaaaaaaa", rt)
	assert.Error(t, err)
	_, err = parseReady([]byte(`nope`), "nvh-aaaaaaaa", rt)
	assert.Error(t, err)
}

func TestResolveBin(t *testing.T) {
	t.Setenv("NEFERWL_BIN", "/opt/neferwl-test")
	b, err := ResolveBin()
	require.NoError(t, err)
	assert.Equal(t, "/opt/neferwl-test", b)
}

func TestCloseReportsErrorAndRemovesRoot(t *testing.T) {
	root, err := os.MkdirTemp("", "nvh-test-")
	require.NoError(t, err)
	t.Cleanup(func() { _ = os.RemoveAll(root) })
	require.NoError(t, os.WriteFile(filepath.Join(root, "f"), []byte("x"), 0o600))
	s := &Session{ID: "nvh-aaaaaaaa", Root: root, RuntimeDir: filepath.Join(root, "rt"), bin: "/bin/false"}
	err = s.Close()
	require.Error(t, err)
	assert.True(t, strings.Contains(err.Error(), "session rm"))
	_, statErr := os.Stat(root)
	assert.True(t, os.IsNotExist(statErr))
	assert.Equal(t, err, s.Close())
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
