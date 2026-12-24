# bnema.dev/libnefer/mux

Building blocks for terminal multiplexers in Go: pane layout, programs on a
pseudo-terminal, and private connections between local processes or to another
machine. It draws nothing and does not interpret escape sequences.

```sh
go get bnema.dev/libnefer/mux
```

Requires Go 1.27.

| Package | What it does |
|---|---|
| `layout` | Tree of splits and stacks: solve positions, split, stack, resize, move and focus panes |
| `agent` | Tell from a pane's process and screen whether an agent CLI is working, blocked or idle |
| `pty` | Run a program on a pseudo-terminal, resize it, hang up its process group |
| `unixsock` | Unix sockets for one user: private files, safe recovery of stale sockets, kernel check of the peer |
| `ssh` | Messages with a remote command through the OpenSSH client |
| `quic` | Messages over one QUIC stream, authenticated with one-time credentials |
| `sshquic` | Open a QUIC connection to a host reached with SSH |
| `frame` | Length-delimited messages over a byte stream, with bounded queues |
| `rawterm` | Raw mode, window size and PTY setup |
| `safedir` | Create or check a directory only the current user can open |

## Lay out panes

A layout uses the unit you give it. `Metrics` holds the sizes in that unit:
cells for a terminal client, pixels for a graphical one.

```go
pixels := layout.Metrics{MinWidth: 200, MinHeight: 80, Gap: 8, TitleHeight: 28}
area := layout.Rect{Width: 1288, Height: 720}

tree := layout.NewTree("editor")
if err := tree.Split("editor", layout.Right, true, "shell", area, pixels); err != nil {
	return err // layout.ErrTooSmall when the panes do not fit
}
placements, ok := layout.Solve(tree.Root, area, pixels)
```

A pane is only an ID, so one tree can hold panes that live on different machines.
An operation that fails leaves the tree unchanged.

## Follow an agent CLI

`agent` knows Claude Code, Codex, opencode and zut. It reads the arguments of the
foreground process and the last 16 rows of the screen, which you give it: it
starts nothing and reads no clock. An agent is working, blocked on the user, or
idle, and a turn that lasted 2 s or more ends with `Done`.

An `agent.Pane` follows one pane. Report its output, scan when `Deadline` is
reached, and give what the scan asks for: the foreground process group, the
arguments of its leader, the rows of the screen. `Cancel` drops a scan you cannot
answer. A pane whose program is no
agent has no deadline until it prints again. See the package example.

## Run a program

```go
p, err := pty.Start(ctx, pty.Options{
	Command: "/bin/sh",
	Env:     append(os.Environ(), "TERM=xterm-256color"),
	Size:    pty.Size{Cols: 80, Rows: 24},
})
if err != nil {
	return err
}
defer p.Close()
```

You choose `TERM` and the directory. `Read` returns `io.EOF` once every process
has left the terminal, and `Close` must be called even then. On Linux, a `Read`
interrupted by `Close` returns `os.ErrClosed`.

`Close` hangs up the program. A background process that ignores the hangup can
survive: cancel the context before `Close` to kill the whole process group.

## Connect local processes

`unixsock.Listen` and `unixsock.Dial` return plain connections, already checked
to belong to the same user. Wrap them with `frame.NewFramer` to exchange
messages.

## Connect to another machine

`ssh.Conn` and `quic.Conn` have the same methods: `Send`, `Recv`, `RecvBounded`
and `Close`.

Through SSH, messages use the standard input and output of a remote command. That
command calls `ssh.Stdio` to get its end of the connection.

```go
cmd := ssh.RemoteCommand("user@host", ssh.CommandOptions{ConnectTimeout: 10 * time.Second}, "app", "serve-stdio")
conn, err := ssh.Dial(ctx, cmd, ssh.Options{})
if err != nil {
	return err
}
defer conn.Close()
```

The remote words reach a POSIX shell or fish literally. `KnownHostsFile` is one
path, in which `ssh` still expands a leading `~` and `${NAME}`.

With `sshquic`, SSH only starts the server and carries one-time credentials. The
traffic then goes directly to the remote host over QUIC, on a free UDP port that
its firewall must let through. On the local side:

```go
ctx, cancel := context.WithTimeout(ctx, time.Minute)
defer cancel()
conn, err := sshquic.Dial(ctx, sshquic.Options{
	Command: ssh.RemoteCommand("user@host", ssh.CommandOptions{}, "app", "serve-start"),
	Host:    "user@host",
	QUIC:    quic.Config{Protocol: "app/1", ServerName: "app"},
})
if err != nil {
	return err
}
defer conn.Close()
```

Without a deadline in `ctx`, `Dial` waits up to 30 s for the credentials, a time
that includes an SSH login prompt, then up to 15 s for the command to exit.

On the remote side, `app serve-start` leaves a server running in the background:

```go
return sshquic.Bootstrap(ctx, sshquic.Helper{
	Path:          executable,
	Args:          []string{"serve"},
	SSHConnection: os.Getenv("SSH_CONNECTION"),
}, os.Stdout)
```

and `app serve` is that server. It prints its credentials, then nothing else on
standard output:

```go
server, readiness, err := quic.NewServer(quic.Config{Protocol: "app/1", ServerName: "app"})
if err != nil {
	return err
}
defer server.Close()
line, err := quic.EncodeReadiness(readiness)
if err != nil {
	return err
}
fmt.Printf("%s\n", line)
conn, err := server.Accept(ctx) // stops listening once the client is connected
if err != nil {
	return err
}
defer func() {
	conn.Close()
	// The last messages are still being sent. If the process exited now, they
	// would be lost.
	closeCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	conn.WaitClosed(closeCtx)
}()
```

Neither `Send` nor `WaitClosed` proves that the peer has read a message: when that
matters, have the peer answer.

`quic.Conn` returns `io.EOF` when the peer closed the connection between two
messages, `io.ErrUnexpectedEOF` when a message was cut, and `quic.ErrLost` after a
timeout or a network failure. `Dial` cannot tell that the server refused the
client: the first `Recv` does, with `quic.ErrRefused`.

Your application keeps these responsibilities:

- **Trust:** SSH checks the host and the user, with the user's own OpenSSH
  configuration. `quic` only checks the credentials you carry, so never send a
  `Readiness` over an insecure channel.
- **Logs:** errors never contain credentials or remote text. `sshquic.Error.Stderr`
  does hold remote text; `sshquic.Error.Failure` is the known cause. `ssh` logs
  remote text only to the `Logger` you give it. An `ssh.Stderr` keeps the last
  4 KiB of clean text, and its `String` returns the last 512 bytes.
- **Terminal:** `quic-go` can write a warning about UDP buffers with the standard
  `log` package, which would damage a full-screen interface. Set
  `QUIC_GO_DISABLE_RECEIVE_BUFFER_WARNING=true` in the environment to turn it off.
- **Names:** the remote commands, their exit codes, the protocol and the server
  name are yours.

## Platforms

Linux and macOS. CI runs the tests on Linux and only type-checks macOS. On
FreeBSD, OpenBSD and NetBSD, `unixsock` builds but its default check refuses
every peer. Other systems are not supported.

## License

MIT, see [LICENSE](LICENSE).
