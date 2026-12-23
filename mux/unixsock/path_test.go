package unixsock_test

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"

	"bnema.dev/libnefer/mux/unixsock"
)

func TestValidatePath(t *testing.T) {
	tests := []struct {
		name string
		path string
		ok   bool
	}{
		{name: "empty", path: ""},
		{name: "relative", path: "s.sock"},
		{name: "unclean", path: "/tmp/a/../s.sock"},
		{name: "trailing separator", path: "/tmp/a/"},
		{name: "root", path: "/"},
		{name: "NUL", path: "/tmp/s\x00.sock"},
		{name: "103 bytes", path: "/" + strings.Repeat("x", 102), ok: true},
		{name: "104 bytes", path: "/" + strings.Repeat("x", 103)},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := unixsock.ValidatePath(tt.path)
			if tt.ok {
				assert.NoError(t, err)
				return
			}
			assert.ErrorIs(t, err, unixsock.ErrPath)
		})
	}
}
