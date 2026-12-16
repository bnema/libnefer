// Request encoding for the ChatGPT Codex Responses API.
//
// Derived from packages/provider/openai_codex.go of zut
// (github.com/bnema/zut), MIT License, Copyright (c) 2026 Patric Eckhart.
// See ../../NOTICE for the full license text.

package chatgpt

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"strings"

	"bnema.dev/libnefer/ai"
	"bnema.dev/libnefer/ai/internal/chatcheck"
)

// Wire types, derived from zut's openai_codex.go.

type inputText struct {
	Type string `json:"type"` // "input_text"
	Text string `json:"text"`
}

type inputImage struct {
	Type     string `json:"type"` // "input_image"
	Detail   string `json:"detail"`
	ImageURL string `json:"image_url"`
}

type outputText struct {
	Type        string `json:"type"` // "output_text"
	Text        string `json:"text"`
	Annotations []any  `json:"annotations"`
}

type inputMessage struct {
	Role    string `json:"role"`
	Content []any  `json:"content"`
}

type outputMessage struct {
	Type    string       `json:"type"` // "message"
	Role    string       `json:"role"`
	Status  string       `json:"status"`
	ID      string       `json:"id"`
	Content []outputText `json:"content"`
}

type functionCall struct {
	Type      string `json:"type"` // "function_call"
	CallID    string `json:"call_id"`
	Name      string `json:"name"`
	Arguments string `json:"arguments"` // JSON string
}

type functionCallOutput struct {
	Type   string `json:"type"` // "function_call_output"
	CallID string `json:"call_id"`
	Output string `json:"output"`
}

type tool struct {
	Type        string          `json:"type"` // "function"
	Name        string          `json:"name"`
	Description string          `json:"description,omitempty"`
	Parameters  json.RawMessage `json:"parameters"`
	// Responses otherwise attempts to normalise schemas into strict mode,
	// which makes non-nullable optional properties required model output.
	Strict bool `json:"strict"`
}

type request struct {
	Model             string `json:"model"`
	Store             bool   `json:"store"`
	Stream            bool   `json:"stream"`
	Instructions      string `json:"instructions,omitempty"`
	Input             []any  `json:"input"`
	Tools             []tool `json:"tools,omitempty"`
	ToolChoice        string `json:"tool_choice,omitempty"`
	ParallelToolCalls bool   `json:"parallel_tool_calls"`
}

// supportsStrictToolSchema reports whether the top-level object already meets
// Responses strict-mode requirements. Deliberately narrow: schemas with nested
// containers or composition stay non-strict. Ported as is from zut.
func supportsStrictToolSchema(raw json.RawMessage) bool {
	var schema struct {
		Type                 string                     `json:"type"`
		Properties           map[string]json.RawMessage `json:"properties"`
		Required             []string                   `json:"required"`
		AdditionalProperties *bool                      `json:"additionalProperties"`
	}
	if json.Unmarshal(raw, &schema) != nil || schema.Type != "object" || schema.AdditionalProperties == nil || *schema.AdditionalProperties {
		return false
	}
	required := make(map[string]struct{}, len(schema.Required))
	for _, name := range schema.Required {
		required[name] = struct{}{}
	}
	if len(required) != len(schema.Properties) {
		return false
	}
	for name, rawProperty := range schema.Properties {
		if _, ok := required[name]; !ok {
			return false
		}
		var property struct {
			Type string `json:"type"`
		}
		if json.Unmarshal(rawProperty, &property) != nil {
			return false
		}
		switch property.Type {
		case "string", "number", "integer", "boolean":
		default:
			return false
		}
	}
	return true
}

// encodeRequest maps req to the Responses API body. ChatRequest.MaxTokens is
// not sent: the ChatGPT Codex backend does not take a token cap.
func encodeRequest(req ai.ChatRequest) (*request, error) {
	model := strings.TrimSpace(req.Model)
	if model == "" {
		return nil, fmt.Errorf("chatgpt: model is required")
	}
	out := &request{
		Model:             model,
		Stream:            true,
		Instructions:      req.System,
		Input:             []any{},
		ParallelToolCalls: true,
	}
	if len(req.Tools) > 0 {
		out.ToolChoice = "auto"
	}
	for _, t := range req.Tools {
		params := t.Schema
		if len(params) == 0 {
			params = json.RawMessage(`{"type":"object","properties":{}}`)
		}
		out.Tools = append(out.Tools, tool{
			Type: "function", Name: t.Name, Description: t.Description,
			Parameters: params, Strict: supportsStrictToolSchema(params),
		})
	}

	if err := chatcheck.Messages(req.Messages, false); err != nil {
		return nil, fmt.Errorf("chatgpt: %w", err)
	}
	msgIdx := 0
	for _, m := range req.Messages {
		switch m.Role {
		case ai.RoleUser:
			content := []any{}
			for _, p := range m.Parts {
				switch v := p.(type) {
				case ai.Text:
					if v.Text != "" {
						content = append(content, inputText{Type: "input_text", Text: v.Text})
					}
				case ai.Image:
					content = append(content, encodeImage(v))
				case ai.ToolResult:
					// function_call_output items are top-level input items:
					// flush text/images gathered so far to keep order.
					if len(content) > 0 {
						out.Input = append(out.Input, inputMessage{Role: "user", Content: content})
						content = []any{}
					}
					res, err := encodeToolResult(v)
					if err != nil {
						return nil, err
					}
					out.Input = append(out.Input, res)
				default:
					return nil, fmt.Errorf("chatgpt: unsupported user part %T", p)
				}
			}
			if len(content) > 0 {
				out.Input = append(out.Input, inputMessage{Role: "user", Content: content})
			}
		case ai.RoleAssistant:
			// One output message per text part and one function_call per
			// tool call, in order.
			for _, p := range m.Parts {
				switch v := p.(type) {
				case ai.Text:
					if v.Text == "" {
						continue
					}
					msgIdx++
					out.Input = append(out.Input, outputMessage{
						Type: "message", Role: "assistant", Status: "completed",
						ID:      fmt.Sprintf("msg_%d", msgIdx),
						Content: []outputText{{Type: "output_text", Text: v.Text, Annotations: []any{}}},
					})
				case ai.ToolCall:
					args := string(v.Args)
					if args == "" {
						args = "{}"
					} else if !validObject(v.Args) {
						return nil, fmt.Errorf("chatgpt: tool call %q arguments are not a JSON object", v.ID)
					}
					out.Input = append(out.Input, functionCall{Type: "function_call", CallID: v.ID, Name: v.Name, Arguments: args})
				case ai.Image:
					return nil, fmt.Errorf("chatgpt: image in an assistant message: %w", ai.ErrUnsupported)
				default:
					return nil, fmt.Errorf("chatgpt: unsupported assistant part %T", p)
				}
			}
		default:
			return nil, fmt.Errorf("chatgpt: unknown role %q", m.Role)
		}
	}
	return out, nil
}

func encodeImage(img ai.Image) inputImage {
	return inputImage{
		Type:     "input_image",
		Detail:   "auto",
		ImageURL: "data:" + img.MIME + ";base64," + base64.StdEncoding.EncodeToString(img.Data),
	}
}

// encodeToolResult flattens a result to the string function_call_output
// carries. That item holds text only, so a result with an image cannot be sent
// faithfully: it is rejected with ai.ErrUnsupported rather than replaced by a
// note. Callers that need the image should put it in a following user message
// themselves.
func encodeToolResult(tr ai.ToolResult) (functionCallOutput, error) {
	var text strings.Builder
	for _, p := range tr.Parts {
		switch v := p.(type) {
		case ai.Text:
			if text.Len() > 0 {
				text.WriteString("\n")
			}
			text.WriteString(v.Text)
		case ai.Image:
			return functionCallOutput{}, fmt.Errorf("chatgpt: images in a tool result: %w", ai.ErrUnsupported)
		}
	}
	return functionCallOutput{Type: "function_call_output", CallID: tr.CallID, Output: text.String()}, nil
}

// validObject reports whether raw is one JSON object.
func validObject(raw json.RawMessage) bool {
	b := bytes.TrimSpace(raw)
	return len(b) > 0 && b[0] == '{' && json.Valid(b)
}
