package claude

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"

	"bnema.dev/libnefer/ai"
	"bnema.dev/libnefer/ai/internal/sse"
)

var _ ai.Chat = (*Chat)(nil)

// fromClaudeCodeToolName reverses toClaudeCodeToolName against the caller's
// tools, so the caller sees the name it declared.
func fromClaudeCodeToolName(name string, tools []ai.Tool) string {
	lower := strings.ToLower(name)
	for _, t := range tools {
		if strings.ToLower(toClaudeCodeToolName(t.Name)) == lower {
			return t.Name
		}
	}
	return name
}

// Stream sends req and streams the response. HTTP 401 returns
// ai.ErrLoginExpired and other non-200 statuses return *ai.HTTPError; response
// bodies are never included in errors. Once streaming, the channel is closed
// after a final Done; cancelling ctx ends it with Done{Err: ctx.Err()}.
func (c *Chat) Stream(ctx context.Context, req ai.ChatRequest) (<-chan ai.Event, error) {
	httpReq, err := c.buildRequest(ctx, req)
	if err != nil {
		return nil, err
	}
	resp, err := c.http.Do(httpReq)
	if err != nil {
		return nil, fmt.Errorf("claude: %w", scrub(err))
	}
	if resp.StatusCode != http.StatusOK {
		defer resp.Body.Close()
		if resp.StatusCode == http.StatusUnauthorized {
			return nil, ai.ErrLoginExpired
		}
		return nil, &ai.HTTPError{Status: resp.StatusCode, Code: errorCode(resp.Body)}
	}
	return c.run(ctx, resp.Body, req.Tools), nil
}

// scrub drops the request URL wrapper from transport errors.
func scrub(err error) error {
	var ue interface{ Unwrap() error }
	if errors.As(err, &ue) {
		return ue.Unwrap()
	}
	return err
}

// errorCode reads the provider error type (never the message) from an error
// body.
func errorCode(r io.Reader) string {
	var b struct {
		Error struct {
			Type string `json:"type"`
		} `json:"error"`
	}
	_ = json.NewDecoder(io.LimitReader(r, 64<<10)).Decode(&b)
	return b.Error.Type
}

type toolAcc struct {
	id, name string
	args     strings.Builder
}

// run streams body as chat events; sse.Run owns body and the delivery rules.
func (c *Chat) run(ctx context.Context, body io.ReadCloser, tools []ai.Tool) <-chan ai.Event {
	var (
		blocks   = map[int]*toolAcc{}
		usage    ai.Usage
		sawUsage bool
	)
	return sse.Run(ctx, "claude", body, sse.Handler{
		Event: func(ev sse.Event, send func(ai.Event) bool) (bool, error) {
			var p struct {
				Index        int `json:"index"`
				ContentBlock struct {
					Type string `json:"type"`
					ID   string `json:"id"`
					Name string `json:"name"`
				} `json:"content_block"`
				Delta struct {
					Type        string `json:"type"`
					Text        string `json:"text"`
					PartialJSON string `json:"partial_json"`
				} `json:"delta"`
				Message struct {
					Usage struct {
						InputTokens  int `json:"input_tokens"`
						OutputTokens int `json:"output_tokens"`
					} `json:"usage"`
				} `json:"message"`
				Usage struct {
					InputTokens  int `json:"input_tokens"`
					OutputTokens int `json:"output_tokens"`
				} `json:"usage"`
				Error struct {
					Type string `json:"type"`
				} `json:"error"`
			}
			if json.Unmarshal([]byte(ev.Data), &p) != nil {
				return false, nil
			}
			switch ev.Name {
			case "content_block_start":
				if p.ContentBlock.Type == "tool_use" {
					blocks[p.Index] = &toolAcc{id: p.ContentBlock.ID, name: fromClaudeCodeToolName(p.ContentBlock.Name, tools)}
				}
			case "content_block_delta":
				switch p.Delta.Type {
				case "text_delta":
					send(ai.TextDelta{Text: p.Delta.Text})
				case "input_json_delta":
					if b, ok := blocks[p.Index]; ok {
						b.args.WriteString(p.Delta.PartialJSON)
					}
				}
			case "content_block_stop":
				if b, ok := blocks[p.Index]; ok {
					delete(blocks, p.Index)
					args := json.RawMessage(b.args.String())
					if len(args) == 0 || !json.Valid(args) {
						args = json.RawMessage("{}")
					}
					send(ai.ToolCallEvent{Call: ai.ToolCall{ID: b.id, Name: b.name, Args: args}})
				}
			case "message_start":
				// Totals are cumulative: assign, don't accumulate.
				usage.InputTokens = p.Message.Usage.InputTokens
				usage.OutputTokens = p.Message.Usage.OutputTokens
				sawUsage = true
			case "message_delta":
				if p.Usage.InputTokens > 0 {
					usage.InputTokens = p.Usage.InputTokens
				}
				if p.Usage.OutputTokens > 0 {
					usage.OutputTokens = p.Usage.OutputTokens
				}
				sawUsage = true
			case "message_stop":
				return true, nil
			case "error":
				return false, errors.New("stream error: " + p.Error.Type)
			}
			return false, nil
		},
		Usage: func() *ai.Usage {
			if !sawUsage {
				return nil
			}
			return &usage
		},
	})
}
