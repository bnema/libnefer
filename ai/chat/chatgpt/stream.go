// Streaming for the ChatGPT Codex Responses API.
//
// Derived from packages/provider/openai_codex.go and sse.go of zut
// (github.com/bnema/zut), MIT License, Copyright (c) 2026 Patric Eckhart.
// See ../../NOTICE for the full license text.

package chatgpt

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

// Stream sends req and streams the response. HTTP 401 returns
// ai.ErrLoginExpired and other non-200 statuses return *ai.HTTPError; response
// bodies are never included in errors. Once streaming, the channel is closed
// after a final Done; cancelling ctx ends it with Done{Err: ctx.Err()}. An
// incomplete response is ai.ErrIncomplete, a stream cut short wraps
// io.ErrUnexpectedEOF, and a provider error event in mid-stream is an
// *ai.StreamError. ChatRequest.MaxTokens and ToolResult.IsError are not sent,
// and an image in a tool result is ai.ErrUnsupported.
func (c *Chat) Stream(ctx context.Context, req ai.ChatRequest) (<-chan ai.Event, error) {
	httpReq, err := c.buildRequest(ctx, req)
	if err != nil {
		return nil, err
	}
	resp, err := c.http.Do(httpReq)
	if err != nil {
		return nil, fmt.Errorf("chatgpt: %w", sse.TransportError(err))
	}
	if resp.StatusCode != http.StatusOK {
		defer resp.Body.Close()
		if resp.StatusCode == http.StatusUnauthorized {
			return nil, ai.ErrLoginExpired
		}
		return nil, &ai.HTTPError{Status: resp.StatusCode, Code: sse.ErrorCode(resp.Body)}
	}
	return c.run(ctx, resp.Body), nil
}

type callAcc struct {
	id, name string
	args     strings.Builder
}

// Terminal failures other than transport errors, distinguishable with
// errors.Is. They carry no provider text.
var (
	// ErrNotCompleted reports a terminal event whose status is not "completed".
	ErrNotCompleted = errors.New("response did not complete")
)

// event is the union of the Responses stream payload fields used here.
type event struct {
	Type        string `json:"type"`
	OutputIndex int    `json:"output_index"`
	Delta       string `json:"delta"`
	Item        struct {
		Type      string `json:"type"`
		CallID    string `json:"call_id"`
		Name      string `json:"name"`
		Arguments string `json:"arguments"`
	} `json:"item"`
	Response struct {
		Status string `json:"status"`
		Usage  *struct {
			InputTokens  int `json:"input_tokens"`
			OutputTokens int `json:"output_tokens"`
		} `json:"usage"`
		IncompleteDetails struct {
			Reason string `json:"reason"`
		} `json:"incomplete_details"`
		Error struct {
			Code string `json:"code"`
		} `json:"error"`
	} `json:"response"`
	Code  string `json:"code"`
	Error struct {
		Code string `json:"code"`
	} `json:"error"`
}

// run streams body as chat events; sse.Run owns body and the delivery rules.
func (c *Chat) run(ctx context.Context, body io.ReadCloser) <-chan ai.Event {
	var (
		calls   = map[int]*callAcc{}
		emitted = map[string]bool{}
		usage   *ai.Usage
	)
	return sse.Run(ctx, "chatgpt", body, sse.Handler{
		Event: func(ev sse.Event, send func(ai.Event) bool) (bool, error) {
			var p event
			if err := json.Unmarshal([]byte(ev.Data), &p); err != nil {
				return false, fmt.Errorf("%w: malformed event", sse.ErrProtocol)
			}
			switch p.Type {
			case "response.output_item.added":
				if p.Item.Type == "function_call" {
					if p.Item.CallID == "" || p.Item.Name == "" {
						return false, fmt.Errorf("%w: function_call without call_id or name", sse.ErrProtocol)
					}
					calls[p.OutputIndex] = &callAcc{id: p.Item.CallID, name: p.Item.Name}
				}
			case "response.output_text.delta":
				if !send(ai.TextDelta{Text: p.Delta}) {
					return false, nil
				}
			case "response.function_call_arguments.delta":
				if a, ok := calls[p.OutputIndex]; ok {
					if a.args.Len()+len(p.Delta) > sse.MaxToolArgs {
						return false, sse.ErrToolArgsSize
					}
					a.args.WriteString(p.Delta)
				}
			case "response.output_item.done":
				a, ok := calls[p.OutputIndex]
				if ok && p.Item.CallID != "" && p.Item.CallID != a.id {
					return false, fmt.Errorf("%w: function_call id differs from its added event", sse.ErrProtocol)
				}
				if !ok {
					// No prior added event: build the call from the item.
					if p.Item.Type != "function_call" {
						break
					}
					if p.Item.CallID == "" || p.Item.Name == "" {
						return false, fmt.Errorf("%w: function_call without call_id or name", sse.ErrProtocol)
					}
					a = &callAcc{id: p.Item.CallID, name: p.Item.Name}
				}
				if emitted[a.id] {
					return false, fmt.Errorf("%w: function_call completed twice", sse.ErrProtocol)
				}
				emitted[a.id] = true
				delete(calls, p.OutputIndex)
				acc, final := a.args.String(), p.Item.Arguments
				if len(final) > sse.MaxToolArgs {
					return false, sse.ErrToolArgsSize
				}
				// The complete final arguments win when present; streamed
				// fragments that disagree with them are a protocol error.
				if final != "" && acc != "" && final != acc {
					return false, fmt.Errorf("%w: tool arguments differ from their deltas", sse.ErrProtocol)
				}
				if final == "" {
					final = acc
				}
				args, err := sse.ToolArgs(final)
				if err != nil {
					return false, err
				}
				if !send(ai.ToolCallEvent{Call: ai.ToolCall{ID: a.id, Name: a.name, Args: args}}) {
					return false, nil
				}
			case "response.completed", "response.done":
				if p.Response.Status != "" && p.Response.Status != "completed" {
					return false, fmt.Errorf("%w: status %q", ErrNotCompleted, sse.SafeCode(p.Response.Status))
				}
				if len(calls) > 0 {
					return false, fmt.Errorf("%w: response completed with an unfinished function call", sse.ErrProtocol)
				}
				if u := p.Response.Usage; u != nil {
					usage = &ai.Usage{InputTokens: u.InputTokens, OutputTokens: u.OutputTokens}
				}
				return true, nil
			case "response.incomplete":
				if r := sse.SafeCode(p.Response.IncompleteDetails.Reason); r != "" {
					return false, fmt.Errorf("%w: %s", ai.ErrIncomplete, r)
				}
				return false, ai.ErrIncomplete
			case "response.failed":
				return false, &ai.StreamError{Code: sse.SafeCode(p.Response.Error.Code)}
			case "error":
				code := p.Error.Code
				if code == "" {
					code = p.Code
				}
				return false, &ai.StreamError{Code: sse.SafeCode(code)}
			}
			return false, nil
		},
		Usage: func() *ai.Usage { return usage },
	})
}
