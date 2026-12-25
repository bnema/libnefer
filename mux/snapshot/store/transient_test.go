package store

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"net"
	"os"
	"syscall"
	"testing"

	"github.com/quic-go/quic-go"
	"github.com/stretchr/testify/require"
)

func TestTransient(t *testing.T) {
	t.Parallel()
	path := func(errno syscall.Errno) error {
		return fmt.Errorf("load: %w", &fs.PathError{Op: "open", Path: "x", Err: errno})
	}
	for _, tt := range []struct {
		name string
		err  error
		want bool
	}{
		{name: "nil"},
		{name: "plain", err: errors.New("damaged")},
		{name: "corrupt", err: withKind(ErrCorrupt, errors.New("invalid object"))},
		{name: "missing", err: path(syscall.ENOENT)},
		{name: "permission", err: path(syscall.EACCES)},
		{name: "no space", err: path(syscall.ENOSPC), want: true},
		{name: "no memory", err: path(syscall.ENOMEM), want: true},
		{name: "too many files", err: path(syscall.EMFILE), want: true},
		{name: "file table full", err: path(syscall.ENFILE), want: true},
		{name: "quota", err: path(syscall.EDQUOT), want: true},
		{name: "temporary", err: path(syscall.EINTR), want: true},
		{name: "network timeout", err: &net.OpError{Op: "read", Err: os.ErrDeadlineExceeded}, want: true},
		// A timeout that does not call itself temporary.
		{name: "idle timeout", err: fmt.Errorf("load: %w", &quic.IdleTimeoutError{}), want: true},
		{name: "cancelled", err: errors.Join(context.Canceled, path(syscall.ENOSPC))},
		{name: "deadline", err: context.DeadlineExceeded},
	} {
		require.Equal(t, tt.want, Transient(tt.err), tt.name)
	}
}
