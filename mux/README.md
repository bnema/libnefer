# bnema.dev/libnefer/mux

Building blocks for terminal multiplexers in Go: pane layout, programs on a
pseudo-terminal, and private connections between local processes. It draws
nothing and does not interpret terminal output.

```sh
go get bnema.dev/libnefer/mux
```

Requires Go 1.27.

| Package | What it does |
|---|---|
| `layout` | Tree of splits and stacks: solve positions, split, stack, resize, move and focus panes |
| `pty` | Run a program on a pseudo-terminal, resize it, end it with its process group |
| `unixsock` | Unix sockets for one user: private files, safe recovery of stale sockets, kernel check of the peer |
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

You choose `TERM` and the directory. `Read` returns `io.EOF` once the program is
gone, and `Close` must be called even then.

## Connect local processes

`unixsock.Listen` and `unixsock.Dial` return plain connections, already checked
to belong to the same user. Wrap them with `frame.NewFramer` to exchange
messages.

## Platforms

Linux and macOS. CI runs the tests on Linux and only type-checks macOS. On other
systems `unixsock` refuses every peer.

## License

MIT, see [LICENSE](LICENSE).
