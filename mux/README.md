# bnema.dev/libnefer/mux

Building blocks for terminal multiplexers in Go: pane layout, programs on a
pseudo-terminal, and private connections between local processes or to another
machine. It draws nothing and does not interpret escape sequences.

## Install

```sh
go get bnema.dev/libnefer/mux
```

Requires Go 1.27.

## Run a shell on a pseudo-terminal

```go
package main

import (
	"context"
	"io"
	"log"
	"os"

	"bnema.dev/libnefer/mux/pty"
	"bnema.dev/libnefer/mux/rawterm"
)

func main() {
	if err := run(); err != nil {
		log.Fatal(err)
	}
}

func run() error {
	fd := int(os.Stdin.Fd())
	cols, rows, err := rawterm.GetSize(fd)
	if err != nil {
		return err
	}
	p, err := pty.Start(context.Background(), pty.Options{
		Command: "/bin/sh",
		Env:     append(os.Environ(), "TERM=xterm-256color"),
		Size:    pty.Size{Cols: cols, Rows: rows},
	})
	if err != nil {
		return err
	}
	defer p.Close() // needed even after the shell exits

	state, err := rawterm.MakeRaw(fd)
	if err != nil {
		return err
	}
	defer rawterm.Restore(fd, state)

	go io.Copy(p, os.Stdin)
	_, err = io.Copy(os.Stdout, p) // returns when the shell exits
	return err
}
```

## Packages

| Package | Use it to |
|---|---|
| `layout` | Split, stack, resize and focus panes ([example](layout/example_test.go)) |
| `agent` | Tell whether an agent CLI in a pane is working, blocked or idle ([example](agent/example_test.go)) |
| `pty` | Run a program on a pseudo-terminal |
| `rawterm` | Set raw mode, get and set the terminal size |
| `unixsock` | Connect processes of the same user |
| `frame` | Send messages over a byte stream |
| `ssh` | Exchange messages with a remote command ([example](ssh/example_test.go)) or forward a Unix socket to it |
| `quic` | Exchange messages, or open many streams, over QUIC with one-time credentials ([server example](quic/example_test.go)) |
| `sshquic` | Start a QUIC server over SSH and connect to it ([example](sshquic/example_test.go)) |
| `safedir` | Create or check a directory private to the current user |
| `kv` | Keep small key/value data in one file |
| `fuzzy` | Rank text against a typed query |
| `snapshot` | Encode and decode terminal session checkpoints |
| `snapshot/store` | Save those checkpoints on disk, crash-safe |
| `daemon` | Run one background process per user |
| `livesocket` | Keep old shells connected to Wayland and SSH agents |

Full reference: `go doc -all bnema.dev/libnefer/mux/<package>`.

## Platforms

Linux and macOS. CI tests Linux and only type-checks macOS. On FreeBSD, OpenBSD
and NetBSD, `unixsock` builds but refuses every peer by default. Other systems
are not supported.

## Pitfalls

- **Trust:** `quic` checks only the credentials you carry. Send a `Readiness` over
  a secure channel such as SSH.
- **Logs:** `sshquic.Error.Stderr` holds remote text. Show `Error.Failure` instead.
  `ssh.Dial` logs remote text to the `Logger` you give it.
- **Terminal:** `quic-go` can print a UDP buffer warning with the `log` package,
  over your full-screen interface. Set
  `QUIC_GO_DISABLE_RECEIVE_BUFFER_WARNING=true`.
- **Exit:** after `quic.Conn.Close`, call `WaitClosed` before the process exits, or
  the last messages can be lost. It does not prove that the peer read them.
- **Processes:** `PTY.Close` can leave a background process running. Cancel the
  `Start` context first to kill the process group.

## License

[MIT](LICENSE)
