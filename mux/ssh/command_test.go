package ssh

import (
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestRemoteCommandQuotesEveryWord(t *testing.T) {
	tests := []struct {
		name    string
		target  string
		command []string
		want    []string
	}{
		{
			name:    "catalog command",
			target:  "arch",
			command: []string{"vev", "cmd", "remote-catalog", "--json"},
			want:    []string{"-T", "--", "arch", "'vev' 'cmd' 'remote-catalog' '--json'"},
		},
		{
			name:    "metacharacters in remote words are quoted",
			target:  "user@host; touch /tmp/pwn",
			command: []string{"vev", "cmd", "remote-catalog; rm -rf /", "--json"},
			want:    []string{"-T", "--", "user@host; touch /tmp/pwn", "'vev' 'cmd' 'remote-catalog; rm -rf /' '--json'"},
		},
		{
			name:    "single quotes are posix escaped",
			target:  "arch",
			command: []string{"it's", "fine"},
			want:    []string{"-T", "--", "arch", "'it'\\''s' 'fine'"},
		},
		{
			name:    "a backslash stays out of the quotes, for fish",
			target:  "arch",
			command: []string{`a\`},
			want:    []string{"-T", "--", "arch", `'a'\\''`},
		},
		{
			name:    "target starting with a dash stays after the terminator",
			target:  "-oProxyCommand=touch /tmp/pwn",
			command: []string{"true"},
			want:    []string{"-T", "--", "-oProxyCommand=touch /tmp/pwn", "'true'"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := RemoteCommand(tt.target, CommandOptions{}, tt.command...)
			require.Equal(t, "ssh", got.Path)
			require.Equal(t, tt.want, got.Args)
		})
	}
}

// The command asks for no terminal and leaves host keys, authentication and
// proxies to the OpenSSH configuration.
func TestRemoteCommandIsStdioOnlyAndTrustPreserving(t *testing.T) {
	cmd := RemoteCommand("user@host; touch /tmp/pwn", CommandOptions{}, "vev", "_mux", "--flag")
	require.Equal(t, "ssh", cmd.Path)
	require.Equal(t, []string{"-T", "--", "user@host; touch /tmp/pwn", "'vev' '_mux' '--flag'"}, cmd.Args)

	flat := strings.Join(cmd.Args, " ")
	require.Contains(t, flat, "-T")
	for _, forbidden := range []string{"StrictHostKeyChecking", "UserKnownHostsFile", "BatchMode", "ProxyCommand"} {
		require.NotContains(t, flat, forbidden)
	}
}

func TestRemoteCommandTrustOptions(t *testing.T) {
	cmd := RemoteCommand("user@host:2222",
		CommandOptions{ConnectTimeout: 30 * time.Second, KnownHostsFile: "/etc/ssh/known_hosts"}, "vev")
	require.Equal(t, []string{
		"-T",
		"-o", "ConnectTimeout=30",
		"-o", "UserKnownHostsFile=/etc/ssh/known_hosts",
		"--", "user@host:2222", "'vev'",
	}, cmd.Args)
	joined := strings.Join(cmd.Args, " ")
	for _, forbidden := range []string{"StrictHostKeyChecking", "BatchMode", "ProxyCommand"} {
		require.NotContains(t, joined, forbidden)
	}
}

// ssh reads back the known hosts file as one literal path.
// real I/O: spawns real subprocesses.
func TestRemoteCommandKnownHostsFileIsOnePath(t *testing.T) {
	if _, err := exec.LookPath("ssh"); err != nil {
		t.Skip("ssh is not installed")
	}
	for _, path := range []string{
		"/tmp/known_hosts", "/tmp/a b/known_hosts", "/tmp/a\tb", `/tmp/a"b`, "/tmp/a'b", `/tmp/a\b`,
		`/tmp/a\ b`, `/tmp/a\`, "/tmp/%h/%%/100%", "/tmp/a#b", "/tmp/a #b", "/tmp/a=b", "/tmp/$HOME",
	} {
		t.Run(path, func(t *testing.T) {
			cmd := RemoteCommand("host", CommandOptions{KnownHostsFile: path})
			out, err := exec.Command(cmd.Path, append([]string{"-F", "/dev/null", "-G"}, cmd.Args...)...).CombinedOutput()
			require.NoError(t, err, "%s", out)
			require.Contains(t, string(out), "\nuserknownhostsfile "+path+"\n")
		})
	}
}

func TestRemoteCommandConnectTimeout(t *testing.T) {
	tests := []struct {
		timeout time.Duration
		want    []string
	}{
		{timeout: -time.Second, want: []string{"-T", "--", "host", ""}},
		{timeout: time.Millisecond, want: []string{"-T", "-o", "ConnectTimeout=1", "--", "host", ""}},
		{timeout: 2500 * time.Millisecond, want: []string{"-T", "-o", "ConnectTimeout=2", "--", "host", ""}},
	}
	for _, tt := range tests {
		t.Run(tt.timeout.String(), func(t *testing.T) {
			require.Equal(t, tt.want, RemoteCommand("host", CommandOptions{ConnectTimeout: tt.timeout}).Args)
		})
	}
}
