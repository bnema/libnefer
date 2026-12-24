//go:build unix

package sshquic

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"
	"syscall"
	"time"

	"bnema.dev/libnefer/mux/quic"
)

// helperReadyTimeout is how long a helper has to print its readiness.
const helperReadyTimeout = 30 * time.Second

// Helper is the program that serves the QUIC connection on the remote side.
type Helper struct {
	// Path and Args are the program and its arguments, run without a shell.
	Path string
	Args []string
	// SSHConnection is the value of $SSH_CONNECTION.
	SSHConnection string
}

// Bootstrap starts h in its own session and writes its readiness to out as one
// line, with the server address of h.SSHConnection, if usable, as SSHAddress.
// The helper must print the line made by quic.EncodeReadiness on its standard
// output, within 30 s and before ctx ends. Its standard input and standard error
// are the null device, and its standard output is closed once the line is read.
//
// On success the helper keeps running, whatever happens to ctx: it must end by
// itself. Bootstrap does not wait for it, so a caller that outlives the helper
// keeps a zombie process until it exits. On error the helper is killed.
//
// The errors never contain the readiness.
func Bootstrap(ctx context.Context, h Helper, out io.Writer) error {
	if h.Path == "" {
		return errors.New("sshquic: empty helper path")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	reader, writer, err := os.Pipe()
	if err != nil {
		return fmt.Errorf("sshquic: helper pipe: %w", err)
	}
	// Closing the reader also releases a read that ctx abandoned.
	defer func() { _ = reader.Close() }()

	// Not CommandContext: ctx must not end a helper that is ready.
	cmd := exec.Command(h.Path, h.Args...)
	// A nil Stdin or Stderr is the null device.
	cmd.Stdout = writer
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	err = cmd.Start()
	_ = writer.Close()
	if err != nil {
		return fmt.Errorf("sshquic: start helper: %w", err)
	}
	if err := forwardReadiness(ctx, reader, h.SSHConnection, out); err != nil {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
		return err
	}
	return cmd.Process.Release()
}

func forwardReadiness(ctx context.Context, r io.Reader, connection string, out io.Writer) error {
	ctx, cancel := context.WithTimeout(ctx, helperReadyTimeout)
	defer cancel()
	readiness, err := quic.ReadReadiness(ctx, r)
	if err != nil {
		return fmt.Errorf("sshquic: read helper readiness: %w", err)
	}
	readiness.SSHAddress = sshServerAddress(connection)
	line, err := quic.EncodeReadiness(readiness)
	if err != nil {
		return fmt.Errorf("sshquic: encode readiness: %w", err)
	}
	if _, err := out.Write(append(line, '\n')); err != nil {
		return fmt.Errorf("sshquic: write readiness: %w", err)
	}
	return nil
}

// sshServerAddress returns the usable server IP of an SSH_CONNECTION value
// ("client_ip client_port server_ip server_port"), or "".
func sshServerAddress(connection string) string {
	fields := strings.Fields(connection)
	if len(fields) != 4 {
		return ""
	}
	return quic.NormalizeSSHAddress(fields[2])
}
