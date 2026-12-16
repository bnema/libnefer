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
| `credentials/filestore` | `auth.json` store; the path is yours (`filestore.DefaultPath(app)` gives `$XDG_STATE_HOME/<app>/auth.json`) |
| `stt/chatgpt`, `stt/anthropic` | transcription (batch and live PCM) |
| `chat/chatgpt`, `chat/claude` | streaming chat with images and tools |

What each provider supports, and the evidence, is in [CAPABILITIES.md](CAPABILITIES.md).

## Log in

```go
path, err := filestore.DefaultPath("myapp") // or any path you choose
if err != nil {
	return err
}
store := filestore.New(path)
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

The store maps providers to the keys nefervox already writes (`ai.Claude` is
stored as `"anthropic"`, `ai.ChatGPT` as `"chatgpt"`; see `filestore.Key`), so
an existing nefervox `auth.json` works as is. Pass `ai.Provider` values, never
the raw keys.

Share one `oauth.Source` per provider and store: build it once and pass it to
every adapter and goroutine. It serializes refreshes, so concurrent callers
cause one token request. Several Sources over one store (two processes) also
work: a refresh that fails because another one already rotated the refresh
token falls back to the newer saved token. When a refresh fails while racing
another process, the Source may still return a stale token, and the provider
then yields `ai.ErrLoginExpired`: retry once on `ai.ErrLoginExpired` before
asking the user to log in again.

`filestore.DefaultPath` ignores a relative `XDG_STATE_HOME`, per the XDG spec,
and falls back to `~/.local/state`.

## Stream a Claude reply with an image and a tool

```go
creds := &oauth.Source{ // one per provider, reused everywhere
	Store:    store,
	Provider: ai.Claude,
	Client:   oauth.Client{Provider: anthropicoauth.Provider},
	AppName:  "myapp",
}
chat := claude.New(claude.Options{Creds: creds})

// Always bound the stream: cancel when you stop reading early, or drain it.
ctx, cancel := context.WithCancel(ctx)
defer cancel()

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
if err != nil { // before ranging: events is nil on error
	if errors.Is(err, ai.ErrLoginExpired) {
		// log in again
	}
	return err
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

**Read until the channel closes, or cancel.** Events are never dropped while
`ctx` is live: if you stop reading without cancelling, the stream blocks. The
`context.WithCancel` and `defer cancel()` above make an early `return` safe;
after cancel the channel ends with a single `Done{Err: context.Canceled}`.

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
  `[redacted]` with `%v`, `%+v`, `%#v`, `fmt` and `slog`, and `ai.Credential`
  also marshals to `"[redacted]"` in JSON. `ai.OAuthToken` and
  `ai.StoredCredential` serialize in clear on purpose: that is the `auth.json`
  format the store writes. Redaction does not cover unexported fields of your
  own types that copy a token, or a secret you format yourself.
- Access tokens only travel in the `Authorization` header (the ChatGPT account
  id in `ChatGPT-Account-Id`); refresh tokens and authorization codes go to the
  provider's token endpoint. None of them appears in URLs, request bodies or
  errors.
- Errors never carry response bodies or request URLs: HTTP failures, in chat
  and in transcription (upload and WebSocket upgrade), are `*ai.HTTPError` with the status and the provider's error code, kept only when
  it is a plain identifier (`[a-z0-9_.-]`, up to 64 characters). A 401 is
  `ai.ErrLoginExpired`. A redirect is never followed (it would forward the
  token) and surfaces as an `*ai.HTTPError` with the 3xx status.
- Malformed or incomplete streams end with an error, never a half result: bad
  tool arguments, a stream cut short (`io.ErrUnexpectedEOF`), or an incomplete
  response: ChatGPT `response.incomplete`, or a Claude `stop_reason` of
  `max_tokens`, `pause_turn` or `model_context_window_exceeded` (both
  `ai.ErrIncomplete`). A provider error event in mid-stream is an
  `*ai.StreamError`.
- The adapters use private endpoints and send the request identity of the
  official clients (Claude Code, Codex CLI). The values were observed by zut and
  are kept as zut sends them. See the unknowns in CAPABILITIES.md.

## Chat limits

- `ChatRequest.MaxTokens` is sent to Claude (8192 when 0) and ignored by
  ChatGPT, whose Codex backend takes no cap.
- `ToolResult.IsError` is sent to Claude and not by ChatGPT, whose
  `function_call_output` has no error flag.
- ChatGPT tool results are text only: an image in one returns an error wrapping
  `ai.ErrUnsupported`. Send the image in a later user message yourself.
- `Usage.InputTokens` is the whole prompt; for Claude it includes cached tokens.
- Parts are values (`ai.Text{...}`); a pointer or nil part is an error. Claude
  wants tool results first in a user message.

## License

MIT, see [LICENSE](LICENSE). Code moved from nefervox and derived from
zut (MIT, © Patric Eckhart) is credited in [NOTICE](NOTICE).
