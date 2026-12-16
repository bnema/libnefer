# Capabilities

`ai.DefaultMatrix` (in `ai.go`) is the code form of this table, and the two
must agree. Each cell names the test that proves it. Every test uses
`httptest` servers or in-process fixtures: nothing here was checked against a
live provider.

| Provider (subscription) | Transcribe | TranscribeStream | Images | Tools |
|---|---|---|---|---|
| ChatGPT | Yes: `/backend-api/transcribe`<br>`stt/chatgpt` `TestTranscribe` | Yes: Realtime `gpt-live-transcribe`<br>`stt/chatgpt` `TestStream` | Yes: Codex Responses `input_image`<br>`chat/chatgpt` `TestBuildRequestImage` | Yes: function tools<br>`chat/chatgpt` `TestStreamFunctionCallRoundTrip` |
| Claude | Yes: `voice_stream` batch mode<br>`stt/anthropic` `TestTranscribe` | Yes: `voice_stream`<br>`stt/anthropic` `TestStreamUpdates` | Yes: Messages image block<br>`chat/claude` `TestBuildRequestImage` | Yes: `tool_use`<br>`chat/claude` `TestStreamToolUseRoundTrip` |

Chat error mapping (401 → `ai.ErrLoginExpired`, 429 → `*ai.HTTPError`) is
covered by `TestStreamUnauthorized` and `TestStreamRateLimited` in both
`chat/chatgpt` and `chat/claude`.

## Known limits

- **ChatGPT chat ignores `ChatRequest.MaxTokens`**: the Codex backend takes no
  token cap.
- **ChatGPT chat ignores `ToolResult.IsError`**: `function_call_output` has no
  error flag. Claude sends it as `is_error`.
- **ChatGPT tool results cannot carry images**: the item is text only, so an
  image in a tool result is an `ai.ErrUnsupported` error
  (`TestBuildRequestRejectsToolResultImages`). The Images cell above is about
  user messages.
- **Claude images**: the media type comes from the image's leading bytes when
  they match PNG, JPEG, GIF or WebP, and otherwise falls back to the MIME the
  caller declared (`TestBuildRequestImage`,
  `TestBuildRequestImageUnknownSignatureKeepsDeclaredMIME`).

## Unknown

Not verified, so not promised:

- **Per-model image limits.** Size and count limits differ by model and are not
  checked. Images are sent as given (Claude: base64 block, media type taken from
  the bytes; ChatGPT: `data:` URL). No resizing.
- **Terms of service and rate limits** for subscription tokens on these
  private endpoints. Both chat adapters send the identity of the official
  client (Claude Code, Codex CLI). zut observed that the backends reject or
  load-shed other identities; that observation is zut's, not re-checked here.
  This can change without notice.
- **Realtime with a subscription token.** The ChatGPT `TranscribeStream` cell
  rests on a fixture test of the protocol; whether the Realtime endpoint
  accepts a subscription token is unchecked until a live check is made.
