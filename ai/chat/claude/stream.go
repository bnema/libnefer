// Streaming for the Claude Messages API.
//
// Derived from packages/provider/anthropic.go and sse.go of zut
// (github.com/bnema/zut), MIT License, Copyright (c) 2026 Patric Eckhart.
// See ../../NOTICE for the full license text.

package claude

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"

	"bnema.dev/libnefer/ai"
	"bnema.dev/libnefer/ai/internal/sse"
)

var _ ai.Chat = (*Chat)(nil)

// Stream sends req and streams the response. HTTP 401 returns
// ai.ErrLoginExpired and other non-200 statuses return *ai.HTTPError; response
// bodies are never included in errors. Once streaming, the channel is closed
// after a final Done; cancelling ctx ends it with Done{Err: ctx.Err()}. A
// truncated reply is ai.ErrIncomplete, a stream cut short wraps
// io.ErrUnexpectedEOF, and a provider error event in mid-stream is an
// *ai.StreamError. Tool names must be unique ignoring the Claude Code aliases:
// "read" and "Read" collide.
func (c *Chat) Stream(ctx context.Context, req ai.ChatRequest) (<-chan ai.Event, error) {
	httpReq, err := c.buildRequest(ctx, req)
	if err != nil {
		return nil, err
	}
	// Immutable before the stream goroutine starts; never reads req again.
	names := newNameLookup(req.Tools)
	resp, err := c.http.Do(httpReq)
	if err != nil {
		return nil, fmt.Errorf("claude: %w", sse.TransportError(err))
	}
	if resp.StatusCode != http.StatusOK {
		defer resp.Body.Close()
		if resp.StatusCode == http.StatusUnauthorized {
			return nil, ai.ErrLoginExpired
		}
		return nil, &ai.HTTPError{Status: resp.StatusCode, Code: sse.ErrorCode(resp.Body)}
	}
	return c.run(ctx, resp.Body, names), nil
}

type toolAcc struct {
	id, name string
	args     strings.Builder
}

// usageWire is a Messages usage object; absent fields stay nil.
type usageWire struct {
	InputTokens              *int `json:"input_tokens"`
	OutputTokens             *int `json:"output_tokens"`
	CacheReadInputTokens     *int `json:"cache_read_input_tokens"`
	CacheCreationInputTokens *int `json:"cache_creation_input_tokens"`
}

// usageTotals holds cumulative counts: later events refresh, never add.
type usageTotals struct {
	seen                            bool
	input, output, cacheRead, cache int
}

func (u *usageTotals) apply(w *usageWire) {
	if w == nil {
		return
	}
	u.seen = true
	for _, f := range []struct {
		src *int
		dst *int
	}{{w.InputTokens, &u.input}, {w.OutputTokens, &u.output}, {w.CacheReadInputTokens, &u.cacheRead}, {w.CacheCreationInputTokens, &u.cache}} {
		if f.src != nil {
			*f.dst = *f.src
		}
	}
}

// usage reports total prompt tokens: input plus cache reads and cache writes.
func (u *usageTotals) usage() *ai.Usage {
	if !u.seen {
		return nil
	}
	return &ai.Usage{InputTokens: u.input + u.cacheRead + u.cache, OutputTokens: u.output}
}

func decode(ev sse.Event, v any) error {
	if err := json.Unmarshal([]byte(ev.Data), v); err != nil {
		return fmt.Errorf("%w: malformed %s event", sse.ErrProtocol, ev.Name)
	}
	return nil
}

// run streams body as chat events; sse.Run owns body and the delivery rules.
func (c *Chat) run(ctx context.Context, body io.ReadCloser, names nameLookup) <-chan ai.Event {
	var (
		blocks = map[int]*toolAcc{}
		totals usageTotals
		stop   string
	)
	return sse.Run(ctx, "claude", body, sse.Handler{
		Event: func(ev sse.Event, send func(ai.Event) bool) (bool, error) {
			switch ev.Name {
			case "content_block_start":
				var p struct {
					Index        int `json:"index"`
					ContentBlock struct {
						Type string `json:"type"`
						ID   string `json:"id"`
						Name string `json:"name"`
					} `json:"content_block"`
				}
				if err := decode(ev, &p); err != nil {
					return false, err
				}
				if p.ContentBlock.Type == "tool_use" {
					if p.ContentBlock.ID == "" || p.ContentBlock.Name == "" {
						return false, fmt.Errorf("%w: tool_use block without id or name", sse.ErrProtocol)
					}
					blocks[p.Index] = &toolAcc{id: p.ContentBlock.ID, name: names.local(p.ContentBlock.Name)}
				}
			case "content_block_delta":
				var p struct {
					Index int `json:"index"`
					Delta struct {
						Type        string `json:"type"`
						Text        string `json:"text"`
						PartialJSON string `json:"partial_json"`
					} `json:"delta"`
				}
				if err := decode(ev, &p); err != nil {
					return false, err
				}
				switch p.Delta.Type {
				case "text_delta":
					if !send(ai.TextDelta{Text: p.Delta.Text}) {
						return false, nil
					}
				case "input_json_delta":
					if b, ok := blocks[p.Index]; ok {
						if b.args.Len()+len(p.Delta.PartialJSON) > sse.MaxToolArgs {
							return false, sse.ErrToolArgsSize
						}
						b.args.WriteString(p.Delta.PartialJSON)
					}
				}
			case "content_block_stop":
				var p struct {
					Index int `json:"index"`
				}
				if err := decode(ev, &p); err != nil {
					return false, err
				}
				if b, ok := blocks[p.Index]; ok {
					delete(blocks, p.Index)
					args, err := sse.ToolArgs(b.args.String())
					if err != nil {
						return false, err
					}
					if !send(ai.ToolCallEvent{Call: ai.ToolCall{ID: b.id, Name: b.name, Args: args}}) {
						return false, nil
					}
				}
			case "message_start":
				var p struct {
					Message struct {
						Usage *usageWire `json:"usage"`
					} `json:"message"`
				}
				if err := decode(ev, &p); err != nil {
					return false, err
				}
				totals.apply(p.Message.Usage)
			case "message_delta":
				var p struct {
					Delta struct {
						StopReason string `json:"stop_reason"`
					} `json:"delta"`
					Usage *usageWire `json:"usage"`
				}
				if err := decode(ev, &p); err != nil {
					return false, err
				}
				if p.Delta.StopReason != "" {
					stop = p.Delta.StopReason
				}
				totals.apply(p.Usage)
			case "message_stop":
				if len(blocks) > 0 {
					return false, fmt.Errorf("%w: stream completed with an unfinished tool call", sse.ErrProtocol)
				}
				switch stop {
				case "max_tokens", "pause_turn", "model_context_window_exceeded":
					return false, fmt.Errorf("%w: stop reason %s", ai.ErrIncomplete, stop)
				}
				return true, nil
			case "error":
				var p struct {
					Error struct {
						Type string `json:"type"`
					} `json:"error"`
				}
				_ = json.Unmarshal([]byte(ev.Data), &p) // best effort: the failure itself is what matters
				return false, &ai.StreamError{Code: sse.SafeCode(p.Error.Type)}
			}
			return false, nil
		},
		Usage: totals.usage,
	})
}
