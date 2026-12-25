# bnema.dev/libnefer/ai

Use a **Claude** or **ChatGPT** subscription from Go, with OAuth login instead
of an API key: stream chat with images and tools, and transcribe audio.

## Install

```sh
go get bnema.dev/libnefer/ai
```

## Log in and chat

```go
package main

import (
	"context"
	"errors"
	"fmt"
	"log"
	"os"

	"bnema.dev/libnefer/ai"
	"bnema.dev/libnefer/ai/chat/claude"
	"bnema.dev/libnefer/ai/credentials/anthropicoauth"
	"bnema.dev/libnefer/ai/credentials/filestore"
	"bnema.dev/libnefer/ai/credentials/oauth"
)

func main() {
	if err := run(context.Background()); err != nil {
		log.Fatal(err)
	}
}

func run(ctx context.Context) error {
	path, err := filestore.DefaultPath("myapp") // ~/.local/state/myapp/auth.json
	if err != nil {
		return err
	}
	store := filestore.New(path)
	client := oauth.Client{Provider: anthropicoauth.Provider}
	// Build one Source per provider and share it.
	creds := &oauth.Source{Store: store, Provider: ai.Claude, Client: client, AppName: "myapp"}
	chat := claude.New(claude.Options{Creds: creds})

	ctx, cancel := context.WithCancel(ctx)
	defer cancel() // ends the stream if we return early

	req := ai.ChatRequest{
		Model: "claude-sonnet-4-5",
		Messages: []ai.Message{{Role: ai.RoleUser, Parts: []ai.Part{
			ai.Text{Text: "Say hello."},
		}}},
	}
	events, err := chat.Stream(ctx, req)
	if errors.Is(err, ai.ErrLoginExpired) {
		events, err = chat.Stream(ctx, req) // retry once
	}
	if errors.Is(err, ai.ErrNotLoggedIn) || errors.Is(err, ai.ErrLoginExpired) {
		login := &oauth.Login{Store: store, Provider: ai.Claude, Client: client, AppName: "myapp", Out: os.Stderr}
		if err := login.Login(ctx); err != nil { // prints the URL to open
			return err
		}
		events, err = chat.Stream(ctx, req)
	}
	if err != nil {
		return err
	}
	for ev := range events {
		switch ev := ev.(type) {
		case ai.TextDelta:
			fmt.Print(ev.Text)
		case ai.Done: // last event
			return ev.Err
		}
	}
	return nil
}
```

For ChatGPT, use `chat/chatgpt`, `chatgptoauth.Provider` and `ai.ChatGPT`.

## Answer a tool call

Declare tools in `ChatRequest.Tools`. On `ai.ToolCallEvent`, keep `ev.Call`,
read until `ai.Done`, run the tool, then stream again (keep any reply text in the
assistant message too):

```go
req.Messages = append(req.Messages,
	ai.Message{Role: ai.RoleAssistant, Parts: []ai.Part{call}},
	ai.Message{Role: ai.RoleUser, Parts: []ai.Part{
		ai.ToolResult{CallID: call.ID, Parts: []ai.Part{ai.Text{Text: output}}},
	}},
)
events, err = chat.Stream(ctx, req)
```

For several calls, put them all in the assistant message and all results in one
user message. Claude requires tool results before any other part.

## Transcribe

`creds` is a ChatGPT `oauth.Source`; `chatgpt` is `stt/chatgpt`:

```go
t := &chatgpt.Transcriber{Credentials: creds}
text, err := t.Transcribe(ctx, ai.Audio{Data: wav, Filename: "clip.wav", MIMEType: "audio/wav"}, "fr")
```

For live audio, call `Stream` with 24 kHz s16le mono PCM.

## Packages

| Package | Use it to |
|---|---|
| `ai` | Use the shared types, ports and errors |
| `chat/claude`, `chat/chatgpt` | Stream chat |
| `stt/anthropic`, `stt/chatgpt` | Transcribe clips or live audio |
| `credentials/oauth` | Log in and refresh tokens |
| `credentials/anthropicoauth`, `credentials/chatgptoauth` | Configure `oauth` |
| `credentials/filestore` | Store logins in `auth.json` |

## Provider support

| Feature | Claude | ChatGPT |
|---|---|---|
| Chat, images, tools | Yes | Yes |
| Transcribe a clip | WAV only: 24 kHz, 16-bit, mono | Yes |
| Live transcription | Yes | Unverified with a subscription token (Realtime) |
| `ChatRequest.MaxTokens` | 8192 if unset | Ignored |
| `ToolResult.IsError` | Sent | Ignored |
| Images in tool results | Yes | No |

Tests use local fakes, not the providers.

## Pitfalls

- The adapters use private provider endpoints with the identity of the official
  clients. This can stop working without notice. Terms of service and rate
  limits are unchecked.
- Read a stream until it closes, or cancel its context. Otherwise it blocks.
- Share one `oauth.Source` per provider. It serializes token refreshes.
- Parts are values: `ai.Text{...}`, not `&ai.Text{...}`.
- `Login` listens on localhost port 53692 (Claude) or 1455 (ChatGPT). The port
  must be free, and the browser must reach it.
- A reply cut by a token or context limit ends with `ai.ErrIncomplete`.
- On `ai.ErrLoginExpired`, retry once before asking the user to log in.
- `auth.json` holds tokens in clear text, readable by your user only.

## Links

Reference: `go doc -all bnema.dev/libnefer/ai`, and the same for each package.

[MIT](LICENSE). Credits: [NOTICE](NOTICE).
