# bnema.dev/libnefer/ai

Subscription-based AI providers for Go: log in with a **ChatGPT** or **Claude**
subscription (OAuth, no API key), then transcribe audio and stream chat with
images and tools. Provider-neutral domain types live in package `ai`; each
provider is an adapter behind a small port.

```
go get bnema.dev/libnefer/ai
```

| Package | What it is |
|---|---|
| `ai` | domain: `Provider`, `Capability`, `Matrix`, errors, redacted `Credential`; ports `CredentialSource`, `CredentialStore`, `Authenticator`, `Transcriber`, `StreamTranscriber`, `Chat` |
| `credentials/oauth` | browser login (`Login`) and token refresh (`Source`) |
| `credentials/chatgptoauth`, `credentials/anthropicoauth` | provider settings for `oauth` |
| `credentials/filestore` | `auth.json` store (`$XDG_STATE_HOME/nefervox/auth.json`) |
| `stt/chatgpt`, `stt/anthropic` | transcription (batch and live PCM) |
| `chat/chatgpt`, `chat/claude` | streaming chat with images and tools |

What each provider supports, and the evidence, is in [CAPABILITIES.md](CAPABILITIES.md).

## Log in

```go
store := filestore.New()
login := &oauth.Login{
	Store:       store,
	Provider:    ai.Claude, // store key
	Client:      oauth.Client{Provider: anthropicoauth.Provider},
	AppName:     "myapp", // shown in the browser page and login hints
	OpenBrowser: openURL, // optional; the URL is always printed to Out too
	Out:         os.Stderr,
}
if err := login.Login(ctx); err != nil {
	return err
}
```

For ChatGPT use `ai.ChatGPT` and `chatgptoauth.Provider`.

## Stream a Claude reply with an image and a tool

```go
creds := &oauth.Source{
	Store:    store,
	Provider: ai.Claude,
	Client:   oauth.Client{Provider: anthropicoauth.Provider},
	AppName:  "myapp",
}
chat := claude.New(claude.Options{Creds: creds})

events, err := chat.Stream(ctx, ai.ChatRequest{
	Model:  "claude-sonnet-4-5",
	System: "Answer briefly.",
	Tools: []ai.Tool{{
		Name:        "read",
		Description: "Read a file",
		Schema:      json.RawMessage(`{"type":"object","properties":{"path":{"type":"string"}},"required":["path"]}`),
	}},
	Messages: []ai.Message{{
		Role: ai.RoleUser,
		Parts: []ai.Part{
			ai.Text{Text: "What is in this picture?"},
			ai.Image{MIME: "image/png", Data: png},
		},
	}},
})
if errors.Is(err, ai.ErrLoginExpired) {
	// log in again
}
for ev := range events {
	switch ev := ev.(type) {
	case ai.TextDelta:
		fmt.Print(ev.Text)
	case ai.ToolCallEvent: // complete call; answer with an ai.ToolResult part
		_ = ev.Call
	case ai.Usage:
		_ = ev
	case ai.Done: // always last; the channel is then closed
		if ev.Err != nil {
			return ev.Err
		}
	}
}
```

To answer a tool call, append the assistant message holding the `ai.ToolCall`,
then a user message holding `ai.ToolResult{CallID: call.ID, Parts: ...}`, and
call `Stream` again. `chat/chatgpt` has the same shape (`chatgpt.New`) and uses
`ai.ChatGPT` credentials. Cancelling `ctx` ends the stream with
`Done{Err: context.Canceled}`.

## Transcribe with ChatGPT

```go
creds := &oauth.Source{
	Store:    store,
	Provider: ai.ChatGPT,
	Client:   oauth.Client{Provider: chatgptoauth.Provider},
	AppName:  "myapp",
}
t := &chatgpt.Transcriber{Credentials: creds} // stt/chatgpt
text, err := t.Transcribe(ctx, ai.Audio{Data: wav, Filename: "clip.wav", MIMEType: "audio/wav"}, "fr")
```

`stt/chatgpt` and `stt/anthropic` also implement `ai.StreamTranscriber` for live
PCM (`ai.SampleRate` Hz, s16le mono).

Before calling a provider, `ai.Require(provider, capability)` returns an
`*ai.UnsupportedError` (`errors.Is(err, ai.ErrUnsupported)`) when the matrix
says the capability does not exist.

## Safety

- `ai.Credential`, `ai.StoredCredential` and `ai.OAuthToken` print as
  `[redacted]` with `%v`, `%+v`, `%#v`, `fmt` and `slog`.
- Tokens only travel in the `Authorization` header (and the ChatGPT account
  header); they never appear in URLs, request bodies or errors.
- Errors never carry response bodies: HTTP failures are `*ai.HTTPError` with
  the status and the provider's error code only. A 401 is `ai.ErrLoginExpired`.
- The adapters use private endpoints with the request identity of the official
  clients (Claude Code, Codex CLI). See the unknowns in CAPABILITIES.md.

## License

MIT, see the repository `LICENSE`. Code moved from nefervox and derived from
zut (MIT, © Patric Eckhart) is credited in [NOTICE](NOTICE).
