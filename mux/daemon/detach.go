//go:build linux || darwin

package daemon

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"syscall"
	"time"
)

// stderrLimit is how much of the end of a launcher's standard error is kept.
const stderrLimit = 4096

// stderrWait bounds the wait for the standard error of a launcher that has
// exited or was killed, while another process keeps it open.
const stderrWait = time.Second

// Command is a program to run.
type Command struct {
	Path string
	// Args are the arguments after the program name, which is Path.
	Args []string
	// Env is the environment as os.Environ returns it; nil means that of the
	// calling process.
	Env []string
	// Dir is the working directory; empty means that of the calling process.
	Dir string
}

// apply sets the environment and directory of cmd.
func (c Command) apply(cmd *exec.Cmd) *exec.Cmd {
	cmd.Env = c.Env
	cmd.Dir = c.Dir
	return cmd
}

// RunLauncher runs a short-lived launcher and waits for it to exit. Once it has,
// a daemon that the launcher started with StartDetached no longer descends from
// the caller, so ending the caller's process tree does not reach it.
//
// The launcher reads and writes /dev/null. When it fails, the error holds the
// last 4 KiB of its standard error. A process that inherited that standard
// error can keep it open: RunLauncher waits one more second for it, and a
// launcher that succeeded stays a success. StartDetached gives it to none.
//
// When ctx ends first, the launcher is killed and the error matches ctx.Err().
// Only the launcher is killed: a daemon it already started keeps running.
func RunLauncher(ctx context.Context, command Command) error {
	var stderr tail
	cmd := command.apply(exec.CommandContext(ctx, command.Path, command.Args...))
	cmd.Stderr = &stderr // Stdin and Stdout are /dev/null when nil.
	cmd.WaitDelay = stderrWait
	err := cmd.Run()
	// ErrWaitDelay only replaces a nil error: the launcher succeeded.
	if err == nil || errors.Is(err, exec.ErrWaitDelay) {
		return nil
	}
	if ctxErr := ctx.Err(); ctxErr != nil && !errors.Is(err, ctxErr) {
		err = fmt.Errorf("%w: %w", ctxErr, err)
	}
	if detail := bytes.TrimSpace(stderr.data); len(detail) > 0 {
		return fmt.Errorf("%w: %s", err, detail)
	}
	return err
}

// StartDetached starts a program in a new session, with its standard streams on
// /dev/null, and does not wait for it. A launcher calls it and exits. A caller
// that lives on does not reap the program.
func StartDetached(command Command) error {
	devNull, err := os.OpenFile(os.DevNull, os.O_RDWR, 0)
	if err != nil {
		return fmt.Errorf("opening %s: %w", os.DevNull, err)
	}
	defer func() { _ = devNull.Close() }()

	cmd := command.apply(exec.Command(command.Path, command.Args...))
	cmd.Stdin = devNull
	cmd.Stdout = devNull
	cmd.Stderr = devNull
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err := cmd.Start(); err != nil {
		return err
	}
	return cmd.Process.Release()
}

// tail keeps the last stderrLimit bytes written to it.
type tail struct{ data []byte }

func (t *tail) Write(p []byte) (int, error) {
	t.data = append(t.data, p...)
	if extra := len(t.data) - stderrLimit; extra > 0 {
		t.data = t.data[:copy(t.data, t.data[extra:])]
	}
	return len(p), nil
}
