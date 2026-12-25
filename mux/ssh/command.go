// Package ssh reaches a remote host through the OpenSSH client. It builds the
// command line, exchanges messages with the remote command over its standard
// input and output, forwards a Unix socket, and reads what the client writes to
// standard error. Host keys, authentication and proxies stay with the user's
// OpenSSH configuration.
package ssh

import (
	"strconv"
	"strings"
	"time"
)

// Command is a program and its arguments, to run without a shell.
type Command struct {
	Path string
	Args []string
}

// CommandOptions are the ssh options a caller can set.
type CommandOptions struct {
	// ConnectTimeout limits the connection attempt. Zero or less keeps the ssh
	// default. ssh counts whole seconds: the fraction is dropped and a shorter
	// timeout becomes one second.
	ConnectTimeout time.Duration
	// KnownHostsFile replaces the user's known hosts files with this one, if
	// not empty. It is one path, spaces and "%" included. As in ssh_config, a
	// leading "~" is a home directory and "${NAME}" is an environment variable,
	// which ssh offers no way to escape.
	KnownHostsFile string
	// Compression compresses the connection. False keeps the ssh configuration.
	Compression bool
	// BatchMode makes ssh fail instead of asking for a password, a passphrase
	// or a host key. False keeps the ssh configuration.
	BatchMode bool
}

// RemoteCommand returns the ssh command that runs argv on target without a
// remote terminal. The remote shell, POSIX or fish, receives every word of argv
// as one literal word. The target follows "--", so ssh never reads it as an option.
func RemoteCommand(target string, o CommandOptions, argv ...string) Command {
	args := append([]string{"-T"}, o.args()...)
	words := make([]string, len(argv))
	for i, word := range argv {
		words[i] = shellQuote(word)
	}
	return Command{Path: "ssh", Args: append(args, "--", target, strings.Join(words, " "))}
}

// args returns the ssh arguments of the options.
func (o CommandOptions) args() []string {
	var args []string
	if o.ConnectTimeout > 0 {
		seconds := max(int(o.ConnectTimeout/time.Second), 1)
		args = append(args, "-o", "ConnectTimeout="+strconv.Itoa(seconds))
	}
	if o.KnownHostsFile != "" {
		args = append(args, "-o", "UserKnownHostsFile="+configPath(o.KnownHostsFile))
	}
	if o.Compression {
		args = append(args, "-o", "Compression=yes")
	}
	if o.BatchMode {
		args = append(args, "-o", "BatchMode=yes")
	}
	return args
}

var configEscaper = strings.NewReplacer(`\`, `\\`, `"`, `\"`)

// configPath writes path as one value of an ssh option, which ssh splits on
// spaces and where "%" starts a token. A plain path is unchanged.
func configPath(path string) string {
	path = strings.ReplaceAll(path, "%", "%%")
	if !strings.ContainsAny(path, " \t\r\n\f\v\"'\\#") {
		return path
	}
	return `"` + configEscaper.Replace(path) + `"`
}

// quoteEscaper leaves the single quotes around a quote or a backslash, which is
// then escaped. fish, unlike POSIX shells, reads a backslash inside single
// quotes as an escape, so none may stay there.
var quoteEscaper = strings.NewReplacer(`'`, `'\''`, `\`, `'\\'`)

// shellQuote quotes s as one word of a POSIX shell or of fish.
func shellQuote(s string) string {
	return "'" + quoteEscaper.Replace(s) + "'"
}
