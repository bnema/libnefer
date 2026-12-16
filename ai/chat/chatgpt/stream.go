package chatgpt

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"

	"bnema.dev/libnefer/ai"
)

var _ ai.Chat = (*Chat)(nil)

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
		return nil, fmt.Errorf("chatgpt: %w", scrub(err))
	}
	if resp.StatusCode != http.StatusOK {
		defer resp.Body.Close()
		if resp.StatusCode == http.StatusUnauthorized {
			return nil, ai.ErrLoginExpired
		}
		return nil, &ai.HTTPError{Status: resp.StatusCode, Code: errorCode(resp.Body)}
	}
	out := make(chan ai.Event, 16)
	go c.run(ctx, resp.Body, out)
	return out, nil
}

// scrub drops the request URL wrapper from transport errors.
func scrub(err error) error {
	var ue interface{ Unwrap() error }
	if errors.As(err, &ue) {
		return ue.Unwrap()
	}
	return err
}

// errorCode reads the provider error code (never the message) from an error
// body.
func errorCode(r io.Reader) string {
	var b struct {
		Code  string `json:"code"`
		Error struct {
			Code string `json:"code"`
			Type string `json:"type"`
		} `json:"error"`
	}
	_ = json.NewDecoder(io.LimitReader(r, 64<<10)).Decode(&b)
	switch {
	case b.Error.Code != "":
		return b.Error.Code
	case b.Error.Type != "":
		return b.Error.Type
	}
	return b.Code
}

type sseEvent struct{ event, data string }

// readSSE parses the stream and calls fn for each event until fn returns
// false, EOF or a read error.
func readSSE(r io.Reader, fn func(sseEvent) bool) error {
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 0, 64*1024), 10*1024*1024)
	var ev sseEvent
	for sc.Scan() {
		line := sc.Text()
		if line == "" {
			if ev != (sseEvent{}) {
				if !fn(ev) {
					return nil
				}
				ev = sseEvent{}
			}
			continue
		}
		if strings.HasPrefix(line, ":") {
			continue
		}
		field, value, _ := strings.Cut(line, ":")
		value = strings.TrimPrefix(value, " ")
		switch field {
		case "event":
			ev.event = value
		case "data":
			if ev.data != "" {
				ev.data += "\n"
			}
			ev.data += value
		}
	}
	if err := sc.Err(); err != nil {
		return err
	}
	if ev != (sseEvent{}) {
		fn(ev)
	}
	return nil
}

type callAcc struct {
	id, name string
	args     strings.Builder
}

func (c *Chat) run(ctx context.Context, body io.ReadCloser, out chan ai.Event) {
	defer close(out)
	defer body.Close()

	// send blocks until the consumer takes ev or ctx ends.
	send := func(ev ai.Event) bool {
		select {
		case out <- ev:
			return true
		case <-ctx.Done():
			return false
		}
	}
	// finish delivers the final events even if the consumer stopped reading:
	// when the buffer is full the oldest event is dropped.
	finish := func(usage *ai.Usage, err error) {
		var evs []ai.Event
		if usage != nil && err == nil {
			evs = append(evs, *usage)
		}
		evs = append(evs, ai.Done{Err: err})
		for _, ev := range evs {
			for sent := false; !sent; {
				select {
				case out <- ev:
					sent = true
				default:
					select {
					case <-out:
					default:
					}
				}
			}
		}
	}

	var (
		calls     = map[int]*callAcc{}
		usage     ai.Usage
		completed bool
		failure   error
	)
	rerr := readSSE(body, func(ev sseEvent) bool {
		if ctx.Err() != nil {
			return false
		}
		var p struct {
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
				Usage struct {
					InputTokens  int `json:"input_tokens"`
					OutputTokens int `json:"output_tokens"`
				} `json:"usage"`
				Error struct {
					Code string `json:"code"`
				} `json:"error"`
			} `json:"response"`
			Code  string `json:"code"`
			Error struct {
				Code string `json:"code"`
			} `json:"error"`
		}
		if json.Unmarshal([]byte(ev.data), &p) != nil {
			return true
		}
		switch p.Type {
		case "response.output_item.added":
			if p.Item.Type == "function_call" {
				calls[p.OutputIndex] = &callAcc{id: p.Item.CallID, name: p.Item.Name}
			}
		case "response.output_text.delta":
			return send(ai.TextDelta{Text: p.Delta})
		case "response.function_call_arguments.delta":
			if a, ok := calls[p.OutputIndex]; ok {
				a.args.WriteString(p.Delta)
			}
		case "response.output_item.done":
			if a, ok := calls[p.OutputIndex]; ok {
				delete(calls, p.OutputIndex)
				args := a.args.String()
				if args == "" {
					args = p.Item.Arguments
				}
				raw := json.RawMessage(args)
				if len(raw) == 0 || !json.Valid(raw) {
					raw = json.RawMessage("{}")
				}
				return send(ai.ToolCallEvent{Call: ai.ToolCall{ID: a.id, Name: a.name, Args: raw}})
			}
		case "response.completed", "response.done":
			usage = ai.Usage{InputTokens: p.Response.Usage.InputTokens, OutputTokens: p.Response.Usage.OutputTokens}
			completed = true
			return false
		case "response.failed":
			failure = errors.New("response failed: " + p.Response.Error.Code)
			return false
		case "error":
			code := p.Error.Code
			if code == "" {
				code = p.Code
			}
			failure = errors.New("stream error: " + code)
			return false
		}
		return true
	})

	switch {
	case ctx.Err() != nil:
		finish(nil, ctx.Err())
	case failure != nil:
		finish(nil, fmt.Errorf("chatgpt: %w", failure))
	case rerr != nil:
		finish(nil, fmt.Errorf("chatgpt: read stream: %w", scrub(rerr)))
	case !completed:
		finish(nil, fmt.Errorf("chatgpt: stream ended early: %w", io.ErrUnexpectedEOF))
	default:
		finish(&usage, nil)
	}
}
