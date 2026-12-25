# vt

`vt` is a terminal emulator core in Go: feed it program output, then read the
screen and its scrollback, or render them to ANSI or HTML. It does not start
processes or manage a PTY; your application does.

## Install

```sh
go get bnema.dev/libnefer/vt
```

Requires Go 1.27. Alpha: APIs and saved-history formats can change.

## Example

```go
package main

import (
	"fmt"
	"strings"

	"bnema.dev/libnefer/vt"
)

func text(row []vt.Cell) string {
	var b strings.Builder
	for _, c := range row {
		switch {
		case c.Continuation: // right half of a wide character
		case c.Rune == 0:
			b.WriteByte(' ')
		default:
			b.WriteRune(c.Rune)
		}
	}
	return strings.TrimRight(b.String(), " ")
}

func main() {
	screen := vt.NewScreenWithHistory(20, 2, vt.HistoryConfig{MaxRows: 1000})
	screen.OnResponse = func(reply []byte) {
		// Write reply to the PTY.
	}

	// In an application, pass each chunk read from the PTY.
	screen.Write([]byte("one\r\ntwo\r\n\x1b[31mthree\x1b[0m"))

	err := screen.History().View().Range(func(row []vt.Cell) bool {
		fmt.Println("history:", text(row)) // one
		return true
	})
	if err != nil {
		fmt.Println(err)
	}
	for y := range screen.Rows() {
		fmt.Println("screen: ", text(screen.RowCells(y))) // two, three
	}
}
```

Call `screen.Resize(columns, rows)` when the terminal size changes.

## Scrollback

`NewScreen` keeps none. `NewScreenWithHistory` keeps the lines that leave the top
of the primary screen, within your `MaxRows`, `MaxBytes` or both.
[Reading, saving and compressing history](docs/history.md).

## Packages

| Package | Use it to |
|---|---|
| `vt` | Parse terminal output, read the screen and history |
| `vt/core` | Work with cells, styles and writable grids |
| `vt/copymode` | Search, select and copy text from history and screen |
| `vt/ansi` | Draw a screen or grid in a terminal |
| `vt/html` | [Draw it in a browser](docs/html.md) |
| `vt/html/browser` | Embed the DOM runtime and decode browser events |
| `vt/graphics` | [Read terminal images](docs/graphics.md) |
| `vt/protocol/kittygraphics` | Parse Kitty graphics commands yourself |
| `vt/protocol/terminalquery` | Probe the terminal you run in |

## Pitfalls

- A `Screen` is not safe for concurrent use. Serialize all calls, or give other
  goroutines a `screen.Snapshot()`.
- Set `OnResponse`, or programs that query the terminal get no reply.
- Callbacks run inside `Write`: keep them short and copy reply bytes you retain.
- `Write` returns nothing, so a `Screen` is not an `io.Writer`.
- For default colors use `vt.DefaultStyle()`. `vt.Style{}` is black on black.
- Assigning a `Frame` shares its cells. Use `Clone()` for a copy.
- Combining marks are dropped, and joined emoji (ZWJ) stay separate characters.
- Only the primary screen reflows on resize. Programs on the alternate screen
  must repaint.

## Links

- API reference: `go doc -all bnema.dev/libnefer/vt`
- [Contributing: benchmarks and checks](docs/performance.md)
- [License: MIT](LICENSE)
