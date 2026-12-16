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
type Part interface{ isPart() }

// Text is plain text.
type Text struct{ Text string }

// Image is inline image data.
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
	CallID  string
	Parts   []Part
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
	Model     string
	System    string
	Messages  []Message
	Tools     []Tool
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
