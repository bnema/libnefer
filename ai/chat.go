package ai

import "encoding/json"

// Role is a chat message author.
type Role string

// Roles.
const (
	RoleUser      Role = "user"
	RoleAssistant Role = "assistant"
)

// Message is one chat turn made of parts.
type Message struct {
	Role  Role
	Parts []Part
}

// Part is a message content item: Text, Image, ToolCall or ToolResult.
//
// Parts are values: use ai.Text{...}, never *ai.Text. A nil part, a pointer
// part, or a part in a message that cannot carry it (a ToolCall outside an
// assistant message, a ToolResult outside a user message) makes a chat adapter
// return an error; nothing is silently dropped. Adapters add their own limits,
// for example Claude wants tool results first in a user message, and ChatGPT
// tool results cannot hold images (ai.ErrUnsupported).
type Part interface{ isPart() }

// Text is plain text.
type Text struct{ Text string }

// Image is inline image data, allowed in user messages and tool results (not
// ChatGPT tool results). It is sent without resizing, and provider size limits
// are not checked. Claude takes the media type from the bytes of a PNG, JPEG,
// GIF or WebP, else from MIME.
type Image struct {
	MIME string
	Data []byte
}

// ToolCall is a model request to run a tool.
type ToolCall struct {
	ID   string
	Name string
	Args json.RawMessage
}

// ToolResult answers a ToolCall. Parts holds Text or Image parts.
type ToolResult struct {
	CallID string
	Parts  []Part
	// IsError marks a failed tool run. Claude sends it as is_error; the ChatGPT
	// Codex function_call_output has no such flag, so it is not sent there.
	IsError bool
}

func (Text) isPart()       {}
func (Image) isPart()      {}
func (ToolCall) isPart()   {}
func (ToolResult) isPart() {}

// Tool declares a function the model may call. Schema is a JSON Schema.
type Tool struct {
	Name        string
	Description string
	Schema      json.RawMessage
}

// ChatRequest is one streaming chat call.
type ChatRequest struct {
	Model    string
	System   string
	Messages []Message
	Tools    []Tool
	// MaxTokens caps the reply. Claude sends it (default 8192 when 0); the
	// ChatGPT Codex backend takes no token cap, so it is ignored there.
	MaxTokens int
}

// Event is an item of a chat stream: TextDelta, ToolCallEvent, Usage or Done.
type Event interface{ isEvent() }

// TextDelta is a chunk of generated text.
type TextDelta struct{ Text string }

// ToolCallEvent is a complete tool call (arguments fully assembled).
type ToolCallEvent struct{ Call ToolCall }

// Usage reports token counts for one response. InputTokens is the total prompt
// size: for Claude it includes cache-read and cache-creation tokens. It is sent
// at most once, only when the provider supplied usage, and never after an
// error.
type Usage struct{ InputTokens, OutputTokens int }

// Done ends the stream; Err is nil on success.
type Done struct{ Err error }

func (TextDelta) isEvent()     {}
func (ToolCallEvent) isEvent() {}
func (Usage) isEvent()         {}
func (Done) isEvent()          {}
