package claude

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"strings"

	"bnema.dev/libnefer/ai"
)

// Wire types, derived from zut's anthropic.go.

type cacheCtrl struct {
	Type string `json:"type"` // "ephemeral"
}

type textBlock struct {
	Type         string     `json:"type"` // "text"
	Text         string     `json:"text"`
	CacheControl *cacheCtrl `json:"cache_control,omitempty"`
}

type imageSource struct {
	Type      string `json:"type"` // "base64"
	MediaType string `json:"media_type"`
	Data      string `json:"data"`
}

type imageBlock struct {
	Type         string      `json:"type"` // "image"
	Source       imageSource `json:"source"`
	CacheControl *cacheCtrl  `json:"cache_control,omitempty"`
}

type toolUseBlock struct {
	Type         string          `json:"type"` // "tool_use"
	ID           string          `json:"id"`
	Name         string          `json:"name"`
	Input        json.RawMessage `json:"input"`
	CacheControl *cacheCtrl      `json:"cache_control,omitempty"`
}

type toolResultBlock struct {
	Type         string          `json:"type"` // "tool_result"
	ToolUseID    string          `json:"tool_use_id"`
	Content      json.RawMessage `json:"content"` // string or array of blocks
	IsError      bool            `json:"is_error,omitempty"`
	CacheControl *cacheCtrl      `json:"cache_control,omitempty"`
}

type message struct {
	Role    string `json:"role"`
	Content []any  `json:"content"`
}

type tool struct {
	Name         string          `json:"name"`
	Description  string          `json:"description,omitempty"`
	InputSchema  json.RawMessage `json:"input_schema"`
	CacheControl *cacheCtrl      `json:"cache_control,omitempty"`
}

type request struct {
	Model     string      `json:"model"`
	MaxTokens int         `json:"max_tokens"`
	System    []textBlock `json:"system,omitempty"`
	Messages  []message   `json:"messages"`
	Tools     []tool      `json:"tools,omitempty"`
	Stream    bool        `json:"stream"`
}

func ephemeral() *cacheCtrl { return &cacheCtrl{Type: "ephemeral"} }

func encodeRequest(req ai.ChatRequest) (*request, error) {
	model := strings.TrimSpace(req.Model)
	if model == "" {
		return nil, fmt.Errorf("claude: model is required")
	}
	maxTok := req.MaxTokens
	if maxTok <= 0 {
		maxTok = defaultMaxTokens
	}
	out := &request{Model: model, MaxTokens: maxTok, Stream: true, Messages: []message{}}

	// OAuth requests MUST begin with the Claude Code identity line or
	// Anthropic rejects them. Cache breakpoints (max 4): identity, system,
	// last tool, last user block.
	out.System = []textBlock{{Type: "text", Text: claudeCodeIdentity, CacheControl: ephemeral()}}
	if req.System != "" {
		out.System = append(out.System, textBlock{Type: "text", Text: req.System, CacheControl: ephemeral()})
	}

	for _, t := range req.Tools {
		schema := t.Schema
		if len(schema) == 0 {
			schema = json.RawMessage(`{"type":"object","properties":{}}`)
		}
		out.Tools = append(out.Tools, tool{
			Name:        toClaudeCodeToolName(t.Name),
			Description: t.Description,
			InputSchema: schema,
		})
	}
	if n := len(out.Tools); n > 0 {
		out.Tools[n-1].CacheControl = ephemeral()
	}

	for _, m := range req.Messages {
		var role string
		switch m.Role {
		case ai.RoleUser:
			role = "user"
		case ai.RoleAssistant:
			role = "assistant"
		default:
			return nil, fmt.Errorf("claude: unknown role %q", m.Role)
		}
		content, err := encodeParts(m.Parts, role == "assistant")
		if err != nil {
			return nil, err
		}
		out.Messages = append(out.Messages, message{Role: role, Content: content})
	}
	tagLastUser(out.Messages)
	return out, nil
}

// tagLastUser marks the last block of the most recent user message.
func tagLastUser(msgs []message) {
	for i := len(msgs) - 1; i >= 0; i-- {
		if msgs[i].Role != "user" {
			continue
		}
		blocks := msgs[i].Content
		if len(blocks) == 0 {
			return
		}
		j := len(blocks) - 1
		switch v := blocks[j].(type) {
		case textBlock:
			v.CacheControl = ephemeral()
			blocks[j] = v
		case imageBlock:
			v.CacheControl = ephemeral()
			blocks[j] = v
		case toolResultBlock:
			v.CacheControl = ephemeral()
			blocks[j] = v
		}
		return
	}
}

func encodeParts(parts []ai.Part, assistant bool) ([]any, error) {
	out := make([]any, 0, len(parts))
	for _, p := range parts {
		switch v := p.(type) {
		case ai.Text:
			if v.Text == "" {
				continue
			}
			out = append(out, textBlock{Type: "text", Text: v.Text})
		case ai.Image:
			// Anthropic only accepts image blocks in user messages.
			if assistant {
				continue
			}
			out = append(out, encodeImage(v))
		case ai.ToolCall:
			args := v.Args
			if len(args) == 0 || !json.Valid(args) {
				args = json.RawMessage("{}")
			}
			out = append(out, toolUseBlock{Type: "tool_use", ID: v.ID, Name: toClaudeCodeToolName(v.Name), Input: args})
		case ai.ToolResult:
			content, err := encodeToolResultContent(v.Parts)
			if err != nil {
				return nil, err
			}
			out = append(out, toolResultBlock{Type: "tool_result", ToolUseID: v.CallID, Content: content, IsError: v.IsError})
		default:
			return nil, fmt.Errorf("claude: unsupported part %T", p)
		}
	}
	return out, nil
}

func encodeImage(img ai.Image) imageBlock {
	return imageBlock{
		Type: "image",
		Source: imageSource{
			Type:      "base64",
			MediaType: reconcileMIME(img.Data, img.MIME),
			Data:      base64.StdEncoding.EncodeToString(img.Data),
		},
	}
}

// reconcileMIME returns the media type implied by the image's magic bytes,
// or the declared one when the signature is unknown. Anthropic rejects the
// request when the declared type disagrees with the bytes. Unlike zut, images
// are never downscaled: that would need golang.org/x/image, and callers are
// expected to send images within Anthropic's size limits.
func reconcileMIME(data []byte, declared string) string {
	switch {
	case bytes.HasPrefix(data, []byte{0x89, 'P', 'N', 'G', 0x0D, 0x0A, 0x1A, 0x0A}):
		return "image/png"
	case bytes.HasPrefix(data, []byte{0xFF, 0xD8, 0xFF}):
		return "image/jpeg"
	case bytes.HasPrefix(data, []byte("GIF87a")), bytes.HasPrefix(data, []byte("GIF89a")):
		return "image/gif"
	case len(data) >= 12 && bytes.Equal(data[:4], []byte("RIFF")) && bytes.Equal(data[8:12], []byte("WEBP")):
		return "image/webp"
	}
	return declared
}

// encodeToolResultContent flattens all-text results to a string, else emits
// an array of text and image blocks.
func encodeToolResultContent(parts []ai.Part) (json.RawMessage, error) {
	var sb strings.Builder
	onlyText := true
	for i, p := range parts {
		t, ok := p.(ai.Text)
		if !ok {
			onlyText = false
			break
		}
		if i > 0 {
			sb.WriteString("\n")
		}
		sb.WriteString(t.Text)
	}
	if onlyText {
		return json.Marshal(sb.String())
	}
	arr := make([]any, 0, len(parts))
	for _, p := range parts {
		switch v := p.(type) {
		case ai.Text:
			arr = append(arr, textBlock{Type: "text", Text: v.Text})
		case ai.Image:
			arr = append(arr, encodeImage(v))
		default:
			return nil, fmt.Errorf("claude: unsupported tool result part %T", p)
		}
	}
	return json.Marshal(arr)
}
