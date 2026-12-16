package chatgpt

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
	creds.EXPECT().Credential(mock.Anything).Return(ai.Credential{Provider: ai.ChatGPT, AccessToken: testToken, AccountID: testAccount}, nil)
	return New(Options{
		Creds:   creds,
		BaseURL: srv.URL,
		HTTP:    &http.Client{Transport: &http.Transport{DisableKeepAlives: true}},
	})
}

func writeSSE(w http.ResponseWriter, data string) {
	fmt.Fprintf(w, "data: %s\n\n", data)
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

func stacks() string {
	buf := make([]byte, 1<<16)
	return string(buf[:runtime.Stack(buf, true)])
}

func TestStreamText(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, "/codex/responses", r.URL.Path)
		assert.Equal(t, testAccount, r.Header.Get("chatgpt-account-id"))
		w.Header().Set("Content-Type", "text/event-stream")
		writeSSE(w, `{"type":"response.created","response":{"id":"resp_1"}}`)
		writeSSE(w, `{"type":"response.output_item.added","output_index":0,"item":{"type":"message","id":"msg_1","role":"assistant","content":[]}}`)
		writeSSE(w, `{"type":"response.output_text.delta","output_index":0,"delta":"Hel"}`)
		writeSSE(w, `{"type":"response.output_text.delta","output_index":0,"delta":"lo"}`)
		writeSSE(w, `{"type":"response.output_item.done","output_index":0,"item":{"type":"message"}}`)
		writeSSE(w, `{"type":"response.completed","response":{"id":"resp_1","usage":{"input_tokens":12,"output_tokens":5}}}`)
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

func TestStreamFunctionCallRoundTrip(t *testing.T) {
	schema := json.RawMessage(`{"type":"object","properties":{}}`)
	calls := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		var body wireBody
		if !assert.NoError(t, json.NewDecoder(r.Body).Decode(&body)) {
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		if calls == 1 {
			writeSSE(w, `{"type":"response.output_item.added","output_index":0,"item":{"type":"reasoning","id":"rs_1"}}`)
			writeSSE(w, `{"type":"response.output_item.done","output_index":0,"item":{"type":"reasoning","id":"rs_1"}}`)
			writeSSE(w, `{"type":"response.output_item.added","output_index":1,"item":{"type":"function_call","id":"fc_1","call_id":"call_1","name":"read","arguments":""}}`)
			writeSSE(w, `{"type":"response.function_call_arguments.delta","output_index":1,"delta":"{\"path\""}`)
			writeSSE(w, `{"type":"response.function_call_arguments.delta","output_index":1,"delta":":\"a\"}"}`)
			writeSSE(w, `{"type":"response.output_item.done","output_index":1,"item":{"type":"function_call","call_id":"call_1","name":"read","arguments":"{\"path\":\"a\"}"}}`)
			writeSSE(w, `{"type":"response.output_item.added","output_index":2,"item":{"type":"function_call","call_id":"call_2","name":"ls"}}`)
			writeSSE(w, `{"type":"response.output_item.done","output_index":2,"item":{"type":"function_call","call_id":"call_2","name":"ls","arguments":""}}`)
			writeSSE(w, `{"type":"response.completed","response":{"usage":{"input_tokens":3,"output_tokens":4}}}`)
			return
		}
		// Second turn: call and output came back with matching call ids.
		require.Len(t, body.Input, 3)
		assert.Equal(t, "function_call", body.Input[1].Type)
		assert.Equal(t, "call_1", body.Input[1].CallID)
		assert.Equal(t, "function_call_output", body.Input[2].Type)
		assert.Equal(t, "call_1", body.Input[2].CallID)
		assert.Equal(t, "files", body.Input[2].Output)
		writeSSE(w, `{"type":"response.output_item.added","output_index":0,"item":{"type":"message"}}`)
		writeSSE(w, `{"type":"response.output_text.delta","output_index":0,"delta":"done"}`)
		writeSSE(w, `{"type":"response.completed","response":{}}`)
	}))
	defer srv.Close()
	c := newChat(t, srv)
	req := ai.ChatRequest{
		Model:    "m",
		Tools:    []ai.Tool{{Name: "read", Schema: schema}, {Name: "ls", Schema: schema}},
		Messages: []ai.Message{{Role: ai.RoleUser, Parts: []ai.Part{ai.Text{Text: "go"}}}},
	}
	ch, err := c.Stream(context.Background(), req)
	require.NoError(t, err)
	evs := collect(t, ch)
	require.Len(t, evs, 4)
	first, ok := evs[0].(ai.ToolCallEvent)
	require.True(t, ok)
	assert.Equal(t, "call_1", first.Call.ID)
	assert.Equal(t, "read", first.Call.Name)
	assert.JSONEq(t, `{"path":"a"}`, string(first.Call.Args))
	second := evs[1].(ai.ToolCallEvent)
	assert.Equal(t, "ls", second.Call.Name)
	assert.JSONEq(t, `{}`, string(second.Call.Args))
	assert.Equal(t, ai.Usage{InputTokens: 3, OutputTokens: 4}, evs[2])
	assert.Equal(t, ai.Done{}, evs[3])

	req.Messages = append(req.Messages,
		ai.Message{Role: ai.RoleAssistant, Parts: []ai.Part{first.Call}},
		ai.Message{Role: ai.RoleUser, Parts: []ai.Part{ai.ToolResult{CallID: first.Call.ID, Parts: []ai.Part{ai.Text{Text: "files"}}}}},
	)
	ch, err = c.Stream(context.Background(), req)
	require.NoError(t, err)
	evs = collect(t, ch)
	assert.Equal(t, ai.TextDelta{Text: "done"}, evs[0])
	assert.Equal(t, ai.Done{}, evs[len(evs)-1])
	assert.Equal(t, 2, calls)
}

func TestStreamUnauthorized(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
		io.WriteString(w, `{"error":{"code":"token_expired","message":"secret-body"}}`)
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
		io.WriteString(w, `{"error":{"code":"rate_limit_exceeded","message":"secret-body"}}`)
	}))
	defer srv.Close()
	ch, err := newChat(t, srv).Stream(context.Background(), ai.ChatRequest{Model: "m"})
	assert.Nil(t, ch)
	var he *ai.HTTPError
	require.ErrorAs(t, err, &he)
	assert.Equal(t, 429, he.Status)
	assert.Equal(t, "rate_limit_exceeded", he.Code)
	assert.NotContains(t, err.Error(), "secret-body")
}

func TestStreamErrorEvents(t *testing.T) {
	for name, data := range map[string]string{
		"error":  `{"type":"error","error":{"code":"model_not_available","message":"secret-body"}}`,
		"failed": `{"type":"response.failed","response":{"error":{"code":"model_not_available","message":"secret-body"}}}`,
	} {
		t.Run(name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				writeSSE(w, `{"type":"response.output_text.delta","output_index":0,"delta":"x"}`)
				writeSSE(w, data)
			}))
			defer srv.Close()
			ch, err := newChat(t, srv).Stream(context.Background(), ai.ChatRequest{Model: "m"})
			require.NoError(t, err)
			evs := collect(t, ch)
			require.Len(t, evs, 2)
			done, ok := evs[1].(ai.Done)
			require.True(t, ok)
			require.Error(t, done.Err)
			assert.Contains(t, done.Err.Error(), "model_not_available")
			assert.NotContains(t, done.Err.Error(), "secret-body")
		})
	}
}

func TestStreamTruncated(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		writeSSE(w, `{"type":"response.output_text.delta","output_index":0,"delta":"x"}`)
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
		writeSSE(w, `{"type":"response.output_item.added","output_index":0,"item":{"type":"message"}}`)
		writeSSE(w, `{"type":"response.output_text.delta","output_index":0,"delta":"first"}`)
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
			writeSSE(w, `{"type":"response.output_text.delta","output_index":0,"delta":"x"}`)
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
