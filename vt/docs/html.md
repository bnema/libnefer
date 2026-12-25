# Browser frontend

`vt/html` turns a screen into JSON updates. `vt/html/browser` provides the script
that applies them to the DOM. [Back to the README](../README.md).

```go
package main

import (
	"io"
	"log"
	"net/http"
	"strings"

	"bnema.dev/libnefer/vt"
	"bnema.dev/libnefer/vt/html"
	"bnema.dev/libnefer/vt/html/browser"
)

func draw(r *html.Renderer, screen *vt.Screen, send func([]byte) error) error {
	damage := screen.CaptureDamage()
	style, styleSet := screen.CursorStyle()
	update, err := r.Prepare(screen, damage.Damage, false, html.Cursor{
		Row: screen.CursorRow(), Column: screen.CursorCol(), Visible: screen.CursorVisible(),
		Style: html.CursorStyle(style), StyleSet: styleSet,
	})
	if err != nil {
		return err
	}
	if err := send(update.JSON()); err != nil {
		_ = update.Abort() // the next draw repeats these changes
		return err
	}
	screen.AcknowledgeDamage(damage.Generation)
	return update.Commit()
}

func serve(path, contentType, body string) {
	http.HandleFunc(path, func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", contentType)
		_, _ = io.Copy(w, strings.NewReader(body))
	})
}

func main() {
	renderer, err := html.New(html.Options{})
	if err != nil {
		log.Fatal(err)
	}
	screen := vt.NewScreen(80, 24)
	screen.Write([]byte("hello"))
	err = draw(renderer, screen, func(update []byte) error {
		log.Printf("%s", update) // send it over your transport
		return nil
	})
	if err != nil {
		log.Fatal(err)
	}

	serve("/terminal.css", "text/css", html.Stylesheet())
	serve("/terminal.js", "text/javascript", browser.JavaScript())
	log.Fatal(http.ListenAndServe("localhost:8080", nil))
}
```

In your page, load both files, then:

```js
const terminal = VevTerminal.mount(element, {
  label: 'Terminal',
  send: event => socket.send(JSON.stringify(event)),
});
socket.onmessage = message => terminal.apply(JSON.parse(message.data));
```

## Your application must

- Provide the page, transport, authentication and sessions.
- Serve `terminal.js` from the same module version as the renderer.
- Decode events with `browser.DecodeEvent` and turn them into PTY bytes.
- Filter or bracket pasted text: it arrives unchanged, control bytes included.
- Call `Reset` when a client reconnects, so that it gets a full snapshot.
- Test accessibility. Screen readers get a plain-text copy, not the grid.

The assets work under a self-only `script-src` and `style-src` CSP. Use a
monospace font. `html.DefaultTheme().CSS()` shows the color properties you can
override.
