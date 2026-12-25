package kittygraphics_test

import (
	"testing"

	"bnema.dev/libnefer/vt/graphics"
	"bnema.dev/libnefer/vt/protocol/kittygraphics"
	"github.com/stretchr/testify/require"
)

func TestHasPendingUpload(t *testing.T) {
	const begin = "\x1b_Ga=t,i=1,f=24,s=2,v=1,m=1;AAAA\x1b\\"
	tests := []struct {
		name, input string
		abort, want bool
	}{
		{name: "new session"},
		{name: "complete upload", input: "\x1b_Ga=t,i=1,f=24,s=1,v=1;AAAA\x1b\\"},
		{name: "begun", input: begin, want: true},
		{name: "continued", input: begin + "\x1b_Gm=1;\x1b\\", want: true},
		{name: "ended", input: begin + "\x1b_Gm=0;AAAA\x1b\\"},
		{name: "failed", input: begin + "\x1b_Gm=0;!!!!\x1b\\"},
		{name: "aborted", input: begin, abort: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			session := kittygraphics.NewSession(graphics.NewScene(graphics.Limits{}))
			_, _ = session.Feed([]byte(tt.input)) // a failed upload is an error
			if tt.abort {
				session.AbortPendingUpload()
			}
			var got bool
			require.Zero(t, testing.AllocsPerRun(10, func() { got = session.HasPendingUpload() }))
			require.Equal(t, tt.want, got)
		})
	}
	require.False(t, (*kittygraphics.Session)(nil).HasPendingUpload())
}
