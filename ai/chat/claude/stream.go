package claude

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
	out := make(chan ai.Event, 16)
	go c.run(ctx, resp.Body, req.Tools, out)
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

type toolAcc struct {
	id, name string
	args     strings.Builder
}

func (c *Chat) run(ctx context.Context, body io.ReadCloser, tools []ai.Tool, out chan ai.Event) {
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
	// finish delivers the final Done even if the consumer stopped reading:
	// when the buffer is full the oldest event is dropped.
	finish := func(usage *ai.Usage, err error) {
		if err == nil && ctx.Err() != nil {
			err = ctx.Err()
		}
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
		blocks   = map[int]*toolAcc{}
		usage    ai.Usage
		sawUsage bool
		stopped  bool
		failure  error
	)
	rerr := readSSE(body, func(ev sseEvent) bool {
		if ctx.Err() != nil {
			return false
		}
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
		if json.Unmarshal([]byte(ev.data), &p) != nil {
			return true
		}
		switch ev.event {
		case "content_block_start":
			if p.ContentBlock.Type == "tool_use" {
				blocks[p.Index] = &toolAcc{id: p.ContentBlock.ID, name: fromClaudeCodeToolName(p.ContentBlock.Name, tools)}
			}
		case "content_block_delta":
			switch p.Delta.Type {
			case "text_delta":
				return send(ai.TextDelta{Text: p.Delta.Text})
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
				return send(ai.ToolCallEvent{Call: ai.ToolCall{ID: b.id, Name: b.name, Args: args}})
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
			stopped = true
			return false
		case "error":
			failure = errors.New(p.Error.Type)
			return false
		}
		return true
	})

	switch {
	case ctx.Err() != nil:
		finish(nil, ctx.Err())
	case failure != nil:
		finish(nil, fmt.Errorf("claude: stream error: %w", failure))
	case rerr != nil:
		finish(nil, fmt.Errorf("claude: read stream: %w", scrub(rerr)))
	case !stopped:
		finish(nil, fmt.Errorf("claude: stream ended early: %w", io.ErrUnexpectedEOF))
	case sawUsage:
		finish(&usage, nil)
	default:
		finish(nil, nil)
	}
}
