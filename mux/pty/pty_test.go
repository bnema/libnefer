//go:build linux || darwin

package pty_test

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"bnema.dev/libnefer/mux/pty"
	"bnema.dev/libnefer/mux/rawterm"
	"github.com/stretchr/testify/require"
)

var _ io.ReadWriteCloser = (*pty.PTY)(nil)

const winsizeHelperEnv = "PTY_TEST_WINSIZE_HELPER"

var initialSize = pty.Size{Cols: 80, Rows: 24}

// start runs o on a PTY that is closed when the test ends. A zero Size in o is
// left as is.
func start(t *testing.T, o pty.Options) *pty.PTY {
	t.Helper()
	if testing.Short() {
		t.Skip("skipping pty integration test in -short mode")
	}
	p, err := pty.Start(t.Context(), o)
	require.NoError(t, err)
	t.Cleanup(func() { _ = p.Close() })
	return p
}

func shell(script string) pty.Options {
	return pty.Options{Command: "sh", Args: []string{"-c", script}, Size: initialSize}
}

// readAll drains r until EOF, with a wall-clock bound.
func readAll(t *testing.T, r io.Reader) string {
	t.Helper()
	type result struct {
		output string
		err    error
	}
	ch := make(chan result, 1)
	go func() {
		var buf bytes.Buffer
		_, err := io.Copy(&buf, r)
		ch <- result{buf.String(), err}
	}()
	select {
	case res := <-ch:
		require.NoError(t, res.err)
		return res.output
	case <-time.After(5 * time.Second):
		t.Fatal("timed out reading from pty")
		return ""
	}
}

// readUntil reads r until marker shows up, with a wall-clock bound.
func readUntil(t *testing.T, r io.Reader, marker string) string {
	t.Helper()
	type result struct {
		output string
		err    error
	}
	ch := make(chan result, 1)
	go func() {
		var output strings.Builder
		buf := make([]byte, 256)
		for !strings.Contains(output.String(), marker) {
			n, err := r.Read(buf)
			output.Write(buf[:n])
			if err != nil {
				ch <- result{output.String(), err}
				return
			}
		}
		ch <- result{output: output.String()}
	}()
	select {
	case res := <-ch:
		if !strings.Contains(res.output, marker) {
			require.NoError(t, res.err, "output: %q", res.output)
		}
		return res.output
	case <-time.After(5 * time.Second):
		t.Fatalf("timed out waiting for %q", marker)
		return ""
	}
}

// real I/O: opens PTYs and runs child processes.
func TestStart_ChildOutputToEOF(t *testing.T) {
	p := start(t, shell("printf hello"))
	require.Equal(t, "hello", readAll(t, p))
}

// real I/O: opens PTYs and runs child processes.
func TestStart_EchoRoundtrip(t *testing.T) {
	p := start(t, pty.Options{Command: "cat", Size: initialSize})
	_, err := io.WriteString(p, "roundtrip\n")
	require.NoError(t, err)
	require.Contains(t, readUntil(t, p, "roundtrip"), "roundtrip")
	// Close terminates the still-running cat.
	require.NoError(t, p.Close())
}

// real I/O: opens PTYs and runs child processes.
func TestStart_Environment(t *testing.T) {
	t.Setenv("PTY_TEST_INHERITED", "inherited")
	t.Setenv("TERM", "outer")
	tests := []struct {
		name string
		env  []string
		want string
	}{
		{name: "nil inherits", want: "inherited|outer"},
		{name: "TERM is unchanged", env: []string{"TERM=custom-term"}, want: "|custom-term"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			o := shell(`printf '%s|%s' "$PTY_TEST_INHERITED" "$TERM"`)
			o.Env = tt.env
			require.Equal(t, tt.want, readAll(t, start(t, o)))
		})
	}
}

// real I/O: runs a child process in a temporary directory.
func TestStart_Dir(t *testing.T) {
	dir, err := filepath.EvalSymlinks(t.TempDir())
	require.NoError(t, err)
	o := shell("pwd -P")
	o.Dir = dir
	require.Equal(t, dir, strings.TrimSpace(readAll(t, start(t, o))))
}

// real I/O: fails to start a child process.
func TestStart_MissingDirLeaksNoChild(t *testing.T) {
	o := shell("sleep 60")
	o.Dir = filepath.Join(t.TempDir(), "missing")
	p, err := pty.Start(t.Context(), o)
	require.ErrorIs(t, err, fs.ErrNotExist)
	require.Nil(t, p)

	// Tests in this package are sequential and close their PTYs, so this
	// process must have no child left, running or zombie.
	_, err = syscall.Wait4(-1, nil, syscall.WNOHANG, nil)
	require.ErrorIs(t, err, syscall.ECHILD)
}

func TestStart_CancelledContext(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	p, err := pty.Start(ctx, shell("exit 0"))
	require.ErrorIs(t, err, context.Canceled)
	require.Nil(t, p)
}

// real I/O: opens PTYs and runs child processes.
func TestForegroundPgid(t *testing.T) {
	p := start(t, shell("sleep 2"))
	pgid, err := p.ForegroundPgid()
	require.NoError(t, err)
	require.Positive(t, pgid)
}

// real I/O: opens PTYs and runs child processes.
func TestResize_SttySize(t *testing.T) {
	tests := []struct {
		name   string
		resize *pty.Size
		want   string
	}{
		{name: "initial size honored before spawn", want: "24 80"},
		{name: "resize before child reads size", resize: &pty.Size{Cols: 120, Rows: 40}, want: "40 120"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			p := start(t, shell("stty -echo; echo READY; read -r release; stty size"))
			readUntil(t, p, "READY\r\n")
			if tt.resize != nil {
				require.NoError(t, p.Resize(*tt.resize))
			}
			_, err := io.WriteString(p, "release\n")
			require.NoError(t, err)
			require.Equal(t, tt.want, strings.TrimSpace(readAll(t, p)))
		})
	}
}

// TestWinsizeHelper is not a test: it is the child of TestSize_Pixels, which
// needs the pixel dimensions that stty does not report.
func TestWinsizeHelper(t *testing.T) {
	if os.Getenv(winsizeHelperEnv) == "" {
		return
	}
	report := func() {
		ws, err := rawterm.GetWinsize(0)
		if err != nil {
			fmt.Println(err)
			os.Exit(1)
		}
		fmt.Printf("<%d %d %d %d>\n", ws.Col, ws.Row, ws.Xpixel, ws.Ypixel)
	}
	report()
	var line string
	_, _ = fmt.Scanln(&line)
	report()
	os.Exit(0)
}

// real I/O: opens PTYs and runs child processes.
func TestSize_Pixels(t *testing.T) {
	tests := []struct {
		name string
		size pty.Size
		want string
	}{
		{name: "both kept", size: pty.Size{Cols: 90, Rows: 30, PixelWidth: 900, PixelHeight: 600}, want: "<90 30 900 600>"},
		{name: "lone width cleared", size: pty.Size{Cols: 90, Rows: 30, PixelWidth: 900}, want: "<90 30 0 0>"},
		{name: "lone height cleared", size: pty.Size{Cols: 90, Rows: 30, PixelHeight: 600}, want: "<90 30 0 0>"},
		{name: "negative cleared", size: pty.Size{Cols: 90, Rows: 30, PixelWidth: -1, PixelHeight: 600}, want: "<90 30 0 0>"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			o := pty.Options{
				Command: os.Args[0],
				Args:    []string{"-test.run=^TestWinsizeHelper$"},
				Env:     append(os.Environ(), winsizeHelperEnv+"=1"),
				Size:    tt.size,
			}
			p := start(t, o)
			require.Contains(t, readUntil(t, p, ">"), tt.want, "at start")

			// Start over from a fully known size so that Resize has to clear it.
			require.NoError(t, p.Resize(pty.Size{Cols: 1, Rows: 1, PixelWidth: 1, PixelHeight: 1}))
			require.NoError(t, p.Resize(tt.size))
			_, err := io.WriteString(p, "again\n")
			require.NoError(t, err)
			require.Contains(t, readAll(t, p), tt.want, "after resize")
		})
	}
}

// real I/O: opens PTYs and runs child processes.
func TestClose_TerminatesLongRunningChild(t *testing.T) {
	// A test runner may ignore SIGHUP (nohup does), which children inherit and a
	// shell cannot undo. A caught signal is reset to its default on exec.
	hangup := make(chan os.Signal, 1)
	signal.Notify(hangup, syscall.SIGHUP)
	t.Cleanup(func() { signal.Stop(hangup) })

	p := start(t, shell("exec sleep 60"))
	pid := p.Pid()

	began := time.Now()
	require.NoError(t, p.Close())
	require.Less(t, time.Since(began), 1500*time.Millisecond, "SIGHUP should end the child before the grace period")

	pollUntil(t, 3*time.Second, func() bool {
		return errors.Is(syscall.Kill(pid, 0), syscall.ESRCH)
	})
}

// real I/O: waits out the grace period of a child ignoring SIGHUP.
func TestClose_KillsChildIgnoringHangup(t *testing.T) {
	p := start(t, shell("trap '' HUP; echo READY; exec sleep 60"))
	readUntil(t, p, "READY")

	began := time.Now()
	require.NoError(t, p.Close())
	require.GreaterOrEqual(t, time.Since(began), 2*time.Second)
	require.ErrorIs(t, syscall.Kill(p.Pid(), 0), syscall.ESRCH)
}

// real I/O: opens PTYs and runs child processes.
func TestClose_Twice(t *testing.T) {
	p := start(t, shell("exit 0"))
	first := p.Close()
	require.NoError(t, first)
	require.Equal(t, first, p.Close())
	require.Error(t, p.Resize(initialSize))
}

func TestSize_OutOfRange(t *testing.T) {
	p := start(t, shell("sleep 60"))
	tests := []struct {
		name  string
		size  pty.Size
		valid bool
	}{
		{name: "zero", valid: true},
		{name: "maximum", size: pty.Size{Cols: 65535, Rows: 65535, PixelWidth: 65535, PixelHeight: 65535}, valid: true},
		{name: "negative pixels are cleared", size: pty.Size{Cols: 80, Rows: 24, PixelWidth: -1, PixelHeight: -1}, valid: true},
		{name: "lone large pixel width is cleared", size: pty.Size{Cols: 80, Rows: 24, PixelWidth: 65536}, valid: true},
		{name: "cols too large", size: pty.Size{Cols: 65536, Rows: 24}},
		{name: "rows too large", size: pty.Size{Cols: 80, Rows: 65536}},
		{name: "pixel width too large", size: pty.Size{Cols: 80, Rows: 24, PixelWidth: 65536, PixelHeight: 1}},
		{name: "pixel height too large", size: pty.Size{Cols: 80, Rows: 24, PixelWidth: 1, PixelHeight: 65536}},
		{name: "negative cols", size: pty.Size{Cols: -1, Rows: 24}},
		{name: "negative rows", size: pty.Size{Cols: 80, Rows: -1}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			o := shell("exit 0")
			o.Size = tt.size
			started, startErr := pty.Start(t.Context(), o)
			resizeErr := p.Resize(tt.size)
			if tt.valid {
				require.NoError(t, startErr)
				require.NoError(t, started.Close())
				require.NoError(t, resizeErr)
				return
			}
			require.ErrorContains(t, startErr, "out of range")
			require.Nil(t, started)
			require.ErrorContains(t, resizeErr, "out of range")
		})
	}
}
