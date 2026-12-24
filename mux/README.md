# bnema.dev/libnefer/mux

Building blocks for terminal multiplexers in Go: pane layout, programs on a
pseudo-terminal, and private connections between local processes or to another
machine. It draws nothing and does not interpret terminal output.

```sh
go get bnema.dev/libnefer/mux
```

Requires Go 1.27.

| Package | What it does |
|---|---|
| `layout` | Tree of splits and stacks: solve positions, split, stack, resize, move and focus panes |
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

Give `ctx` a deadline: a remote command that prints its credentials and then
hangs blocks `Dial` until `ctx` ends.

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
conn, err := server.Accept(ctx)
```

Your application keeps these responsibilities:

- **Trust:** SSH checks the host and the user, with the user's own OpenSSH
  configuration. `quic` only checks the credentials you carry, so never send a
  `Readiness` over an insecure channel.
- **Logs:** errors never contain credentials or remote text. `sshquic.Error.Stderr`
  does hold remote text; `ssh.Classify` turns it into a known cause. `ssh` logs
  remote text only to the `Logger` you give it.
- **Names:** the remote commands, their exit codes, the protocol and the server
  name are yours.

## Platforms

Linux and macOS. CI runs the tests on Linux and only type-checks macOS. On
FreeBSD, OpenBSD and NetBSD, `unixsock` builds but its default check refuses
every peer. Other systems are not supported.

## License

MIT, see [LICENSE](LICENSE).
