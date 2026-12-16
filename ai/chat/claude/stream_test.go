package claude

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"runtime"
	"testing"
	"time"

	"bnema.dev/libnefer/ai"
	aimocks "bnema.dev/libnefer/ai/internal/mocks/ai"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
)

// newChat returns an adapter against srv with keep-alives off, so closing the
// server leaves no transport goroutines behind.
func newChat(t *testing.T, srv *httptest.Server) *Chat {
	t.Helper()
	creds := aimocks.NewMockCredentialSource(t)
	creds.EXPECT().Credential(mock.Anything).Return(ai.Credential{Provider: ai.Claude, AccessToken: testToken}, nil)
	return New(Options{
		Creds:   creds,
		BaseURL: srv.URL,
		HTTP:    &http.Client{Transport: &http.Transport{DisableKeepAlives: true}},
	})
}

func writeSSE(w http.ResponseWriter, event, data string) {
	fmt.Fprintf(w, "event: %s\ndata: %s\n\n", event, data)
	if f, ok := w.(http.Flusher); ok {
		f.Flush()
	}
}

func collect(t *testing.T, ch <-chan ai.Event) []ai.Event {
	t.Helper()
	var evs []ai.Event
	for ev := range ch {
		evs = append(evs, ev)
	}
	require.NotEmpty(t, evs)
	return evs
}

func TestStreamText(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		writeSSE(w, "message_start", `{"type":"message_start","message":{"usage":{"input_tokens":12,"output_tokens":1}}}`)
		writeSSE(w, "ping", `{"type":"ping"}`)
		writeSSE(w, "content_block_start", `{"index":0,"content_block":{"type":"text","text":""}}`)
		writeSSE(w, "content_block_delta", `{"index":0,"delta":{"type":"text_delta","text":"Hel"}}`)
		writeSSE(w, "content_block_delta", `{"index":0,"delta":{"type":"text_delta","text":"lo"}}`)
		writeSSE(w, "content_block_stop", `{"index":0}`)
		writeSSE(w, "message_delta", `{"delta":{"stop_reason":"end_turn"},"usage":{"output_tokens":5}}`)
		writeSSE(w, "message_stop", `{}`)
	}))
	defer srv.Close()
	ch, err := newChat(t, srv).Stream(context.Background(), ai.ChatRequest{
		Model:    "m",
		Messages: []ai.Message{{Role: ai.RoleUser, Parts: []ai.Part{ai.Text{Text: "hi"}}}},
	})
	require.NoError(t, err)
	assert.Equal(t, []ai.Event{
		ai.TextDelta{Text: "Hel"},
		ai.TextDelta{Text: "lo"},
		ai.Usage{InputTokens: 12, OutputTokens: 5},
		ai.Done{},
	}, collect(t, ch))
}

func TestStreamToolUseRoundTrip(t *testing.T) {
	schema := json.RawMessage(`{"type":"object","properties":{}}`)
	calls := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		var body wireBody
		if !assert.NoError(t, json.NewDecoder(r.Body).Decode(&body)) {
			return
		}
		assert.Equal(t, "Bearer "+testToken, r.Header.Get("authorization"))
		w.Header().Set("Content-Type", "text/event-stream")
		if calls == 1 {
			assert.Equal(t, "Bash", body.Tools[0].Name)
			writeSSE(w, "content_block_start", `{"index":0,"content_block":{"type":"text","text":""}}`)
			writeSSE(w, "content_block_delta", `{"index":0,"delta":{"type":"text_delta","text":"ok"}}`)
			writeSSE(w, "content_block_stop", `{"index":0}`)
			writeSSE(w, "content_block_start", `{"index":1,"content_block":{"type":"tool_use","id":"call-1","name":"Bash","input":{}}}`)
			writeSSE(w, "content_block_delta", `{"index":1,"delta":{"type":"input_json_delta","partial_json":"{\"cmd\""}}`)
			writeSSE(w, "content_block_delta", `{"index":1,"delta":{"type":"input_json_delta","partial_json":":\"ls\"}"}}`)
			writeSSE(w, "content_block_stop", `{"index":1}`)
			writeSSE(w, "content_block_start", `{"index":2,"content_block":{"type":"tool_use","id":"call-2","name":"ListMcpResourcesTool","input":{}}}`)
			writeSSE(w, "content_block_stop", `{"index":2}`)
			writeSSE(w, "message_delta", `{"delta":{"stop_reason":"tool_use"},"usage":{"output_tokens":9}}`)
			writeSSE(w, "message_stop", `{}`)
			return
		}
		// Second turn: the tool call and its result came back with matching ids.
		require.Len(t, body.Messages, 3)
		assert.Equal(t, "Bash", body.Messages[1].Content[0].Name)
		assert.Equal(t, "call-1", body.Messages[1].Content[0].ID)
		assert.Equal(t, "call-1", body.Messages[2].Content[0].ToolUseID)
		writeSSE(w, "content_block_delta", `{"index":0,"delta":{"type":"text_delta","text":"done"}}`)
		writeSSE(w, "message_stop", `{}`)
	}))
	defer srv.Close()
	c := newChat(t, srv)
	req := ai.ChatRequest{
		Model:    "m",
		Tools:    []ai.Tool{{Name: "bash", Schema: schema}, {Name: "mcp_list_resources", Schema: schema}},
		Messages: []ai.Message{{Role: ai.RoleUser, Parts: []ai.Part{ai.Text{Text: "go"}}}},
	}
	ch, err := c.Stream(context.Background(), req)
	require.NoError(t, err)
	evs := collect(t, ch)
	require.Len(t, evs, 5)
	assert.Equal(t, ai.TextDelta{Text: "ok"}, evs[0])
	first, ok := evs[1].(ai.ToolCallEvent)
	require.True(t, ok)
	assert.Equal(t, "call-1", first.Call.ID)
	assert.Equal(t, "bash", first.Call.Name)
	assert.JSONEq(t, `{"cmd":"ls"}`, string(first.Call.Args))
	second := evs[2].(ai.ToolCallEvent)
	assert.Equal(t, "mcp_list_resources", second.Call.Name)
	assert.JSONEq(t, `{}`, string(second.Call.Args))
	assert.Equal(t, ai.Usage{OutputTokens: 9}, evs[3])
	assert.Equal(t, ai.Done{}, evs[4])

	req.Messages = append(req.Messages,
		ai.Message{Role: ai.RoleAssistant, Parts: []ai.Part{first.Call}},
		ai.Message{Role: ai.RoleUser, Parts: []ai.Part{ai.ToolResult{CallID: first.Call.ID, Parts: []ai.Part{ai.Text{Text: "files"}}}}},
	)
	ch, err = c.Stream(context.Background(), req)
	require.NoError(t, err)
	assert.Equal(t, []ai.Event{ai.TextDelta{Text: "done"}, ai.Done{}}, collect(t, ch))
	assert.Equal(t, 2, calls)
}

func TestStreamUnauthorized(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
		io.WriteString(w, `{"error":{"type":"authentication_error","message":"secret-body"}}`)
	}))
	defer srv.Close()
	ch, err := newChat(t, srv).Stream(context.Background(), ai.ChatRequest{Model: "m"})
	assert.Nil(t, ch)
	assert.ErrorIs(t, err, ai.ErrLoginExpired)
	assert.NotContains(t, err.Error(), "secret-body")
}

func TestStreamRateLimited(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusTooManyRequests)
		io.WriteString(w, `{"error":{"type":"rate_limit_error","message":"secret-body"}}`)
	}))
	defer srv.Close()
	ch, err := newChat(t, srv).Stream(context.Background(), ai.ChatRequest{Model: "m"})
	assert.Nil(t, ch)
	var he *ai.HTTPError
	require.ErrorAs(t, err, &he)
	assert.Equal(t, 429, he.Status)
	assert.Equal(t, "rate_limit_error", he.Code)
	assert.NotContains(t, err.Error(), "secret-body")
}

func TestStreamErrorEvent(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		writeSSE(w, "content_block_delta", `{"index":0,"delta":{"type":"text_delta","text":"x"}}`)
		writeSSE(w, "error", `{"type":"error","error":{"type":"overloaded_error","message":"secret-body"}}`)
	}))
	defer srv.Close()
	ch, err := newChat(t, srv).Stream(context.Background(), ai.ChatRequest{Model: "m"})
	require.NoError(t, err)
	evs := collect(t, ch)
	require.Len(t, evs, 2)
	done, ok := evs[1].(ai.Done)
	require.True(t, ok)
	require.Error(t, done.Err)
	assert.Contains(t, done.Err.Error(), "overloaded_error")
	assert.NotContains(t, done.Err.Error(), "secret-body")
}

func TestStreamTruncated(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		writeSSE(w, "content_block_delta", `{"index":0,"delta":{"type":"text_delta","text":"x"}}`)
	}))
	defer srv.Close()
	ch, err := newChat(t, srv).Stream(context.Background(), ai.ChatRequest{Model: "m"})
	require.NoError(t, err)
	evs := collect(t, ch)
	done := evs[len(evs)-1].(ai.Done)
	assert.ErrorIs(t, done.Err, io.ErrUnexpectedEOF)
}

func TestStreamCancelMidStream(t *testing.T) {
	before := runtime.NumGoroutine()
	release := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		writeSSE(w, "content_block_delta", `{"index":0,"delta":{"type":"text_delta","text":"first"}}`)
		select {
		case <-r.Context().Done():
		case <-release:
		}
	}))
	ctx, cancel := context.WithCancel(context.Background())
	ch, err := newChat(t, srv).Stream(ctx, ai.ChatRequest{Model: "m"})
	require.NoError(t, err)
	assert.Equal(t, ai.TextDelta{Text: "first"}, <-ch)
	cancel()
	evs := collect(t, ch)
	assert.Equal(t, ai.Done{Err: context.Canceled}, evs[len(evs)-1])
	_, open := <-ch
	assert.False(t, open, "channel must be closed")
	close(release)
	srv.Close()
	// Poll by hand: require.Eventually runs its condition in its own goroutine.
	deadline := time.Now().Add(2 * time.Second)
	for runtime.NumGoroutine() > before && time.Now().Before(deadline) {
		runtime.Gosched()
	}
	require.LessOrEqual(t, runtime.NumGoroutine(), before, "goroutine leak:\n%s", stacks())
}

func TestStreamCancelWithoutReader(t *testing.T) {
	// A consumer that stops reading must not wedge the goroutine after cancel.
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		for i := 0; i < 100; i++ {
			writeSSE(w, "content_block_delta", `{"index":0,"delta":{"type":"text_delta","text":"x"}}`)
		}
		<-r.Context().Done()
	}))
	defer srv.Close()
	ctx, cancel := context.WithCancel(context.Background())
	ch, err := newChat(t, srv).Stream(ctx, ai.ChatRequest{Model: "m"})
	require.NoError(t, err)
	<-ch
	cancel()
	evs := collect(t, ch)
	assert.Equal(t, ai.Done{Err: context.Canceled}, evs[len(evs)-1])
}

func stacks() string {
	buf := make([]byte, 1<<16)
	return string(buf[:runtime.Stack(buf, true)])
}
