package ssh

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestClassify(t *testing.T) {
	tests := []struct {
		name   string
		stderr string
		want   Failure
	}{
		{name: "openssh key refused", stderr: "user@example.test: Permission denied (publickey).", want: FailureAuthentication},
		{name: "go ssh no methods", stderr: "ssh: handshake failed: ssh: unable to authenticate, attempted methods [none password], no supported methods remain", want: FailureAuthentication},
		{name: "browser login required", stderr: "SSH authentication required.\nPlease do the SSO login in your browser.", want: FailureAuthentication},
		{name: "unknown host key", stderr: "Host key verification failed.", want: FailureTrust},
		{name: "changed host key", stderr: "WARNING: REMOTE HOST IDENTIFICATION HAS CHANGED!", want: FailureTrust},
		{name: "timeout", stderr: "ssh: connect to host example.test port 22: Connection timed out", want: FailureTimeout},
		{name: "remote shell permission stays generic", stderr: "bash: /usr/local/bin/vev: Permission denied", want: FailureNone},
		{name: "refused stays generic", stderr: "connect: connection refused", want: FailureNone},
		{name: "empty", stderr: "", want: FailureNone},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			require.Equal(t, tt.want, Classify(tt.stderr))
		})
	}
}

func TestFailureString(t *testing.T) {
	require.Equal(t, "none", FailureNone.String())
	require.Equal(t, "trust", FailureTrust.String())
	require.Equal(t, "authentication", FailureAuthentication.String())
	require.Equal(t, "timeout", FailureTimeout.String())
	require.Equal(t, "unknown", Failure(200).String())
}
