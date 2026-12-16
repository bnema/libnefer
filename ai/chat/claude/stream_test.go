package claude

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"bnema.dev/libnefer/ai"
	aimocks "bnema.dev/libnefer/ai/internal/mocks/ai"
	"bnema.dev/libnefer/ai/internal/sse"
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
	// Handlers never assert: they hand each decoded request to the test
	// goroutine, so a failure is reported where the test can stop.
	reqs := make(chan wireBody, 2)
	var turn atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body wireBody
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			http.Error(w, "bad body", http.StatusBadRequest)
			return
		}
		reqs <- body
		w.Header().Set("Content-Type", "text/event-stream")
		if turn.Add(1) == 1 {
			writeSSE(w, "content_block_start", `{"index":0,"content_block":{"type":"text","text":""}}`)
			writeSSE(w, "content_block_delta", `{"index":0,"delta":{"type":"text_delta","text":"ok"}}`)
			writeSSE(w, "content_block_stop", `{"index":0}`)
			// Two tool calls whose argument fragments interleave.
			writeSSE(w, "content_block_start", `{"index":1,"content_block":{"type":"tool_use","id":"call-1","name":"Bash","input":{}}}`)
			writeSSE(w, "content_block_start", `{"index":2,"content_block":{"type":"tool_use","id":"call-2","name":"ListMcpResourcesTool","input":{}}}`)
			writeSSE(w, "content_block_delta", `{"index":1,"delta":{"type":"input_json_delta","partial_json":"{\"cmd\""}}`)
			writeSSE(w, "content_block_delta", `{"index":2,"delta":{"type":"input_json_delta","partial_json":"{\"uri\""}}`)
			writeSSE(w, "content_block_delta", `{"index":1,"delta":{"type":"input_json_delta","partial_json":":\"ls\"}"}}`)
			writeSSE(w, "content_block_delta", `{"index":2,"delta":{"type":"input_json_delta","partial_json":":\"file:///x\"}"}}`)
			writeSSE(w, "content_block_stop", `{"index":2}`)
			writeSSE(w, "content_block_stop", `{"index":1}`)
			writeSSE(w, "message_delta", `{"delta":{"stop_reason":"tool_use"},"usage":{"output_tokens":9}}`)
			writeSSE(w, "message_stop", `{}`)
			return
		}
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
	first := <-reqs
	require.Len(t, first.Tools, 2)
	assert.Equal(t, "Bash", first.Tools[0].Name)
	assert.Equal(t, "ListMcpResourcesTool", first.Tools[1].Name)

	// Calls complete in the order their blocks stop: index 2, then index 1.
	require.Len(t, evs, 5)
	assert.Equal(t, ai.TextDelta{Text: "ok"}, evs[0])
	byID := map[string]ai.ToolCall{}
	for _, ev := range evs[1:3] {
		call, ok := ev.(ai.ToolCallEvent)
		require.True(t, ok)
		byID[call.Call.ID] = call.Call
	}
	require.Len(t, byID, 2)
	assert.Equal(t, "bash", byID["call-1"].Name)
	assert.JSONEq(t, `{"cmd":"ls"}`, string(byID["call-1"].Args))
	assert.Equal(t, "mcp_list_resources", byID["call-2"].Name)
	assert.JSONEq(t, `{"uri":"file:///x"}`, string(byID["call-2"].Args))
	assert.Equal(t, ai.Usage{OutputTokens: 9}, evs[3])
	assert.Equal(t, ai.Done{}, evs[4])

	// Replay both calls and both results.
	req.Messages = append(req.Messages,
		ai.Message{Role: ai.RoleAssistant, Parts: []ai.Part{byID["call-1"], byID["call-2"]}},
		ai.Message{Role: ai.RoleUser, Parts: []ai.Part{
			ai.ToolResult{CallID: "call-1", Parts: []ai.Part{ai.Text{Text: "files"}}},
			ai.ToolResult{CallID: "call-2", IsError: true, Parts: []ai.Part{ai.Text{Text: "denied"}}},
		}},
	)
	ch, err = c.Stream(context.Background(), req)
	require.NoError(t, err)
	assert.Equal(t, []ai.Event{ai.TextDelta{Text: "done"}, ai.Done{}}, collect(t, ch))

	second := <-reqs
	require.Len(t, second.Messages, 3)
	uses := second.Messages[1].Content
	require.Len(t, uses, 2)
	assert.Equal(t, []string{"call-1", "call-2"}, []string{uses[0].ID, uses[1].ID})
	assert.Equal(t, []string{"Bash", "ListMcpResourcesTool"}, []string{uses[0].Name, uses[1].Name})
	results := second.Messages[2].Content
	require.Len(t, results, 2)
	assert.Equal(t, "call-1", results[0].ToolUseID)
	assert.JSONEq(t, `"files"`, string(results[0].Content))
	assert.False(t, results[0].IsError)
	assert.Equal(t, "call-2", results[1].ToolUseID)
	assert.JSONEq(t, `"denied"`, string(results[1].Content))
	assert.True(t, results[1].IsError)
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
	// The handler must not depend on the server noticing the client's close
	// (it only watches the connection once the request body is consumed), so
	// the test releases it explicitly before srv.Close waits for it.
	release := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		for i := 0; i < 100; i++ {
			writeSSE(w, "content_block_delta", `{"index":0,"delta":{"type":"text_delta","text":"x"}}`)
		}
		select {
		case <-r.Context().Done():
		case <-release:
		}
	}))
	defer srv.Close()
	defer close(release)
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

// streamOf serves the given SSE frames (event name, data) and returns the
// events of a Stream call.
func streamOf(t *testing.T, req ai.ChatRequest, frames ...[2]string) []ai.Event {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		for _, f := range frames {
			writeSSE(w, f[0], f[1])
		}
	}))
	defer srv.Close()
	req.Model = "m"
	ch, err := newChat(t, srv).Stream(context.Background(), req)
	require.NoError(t, err)
	return collect(t, ch)
}

func lastDone(t *testing.T, evs []ai.Event) ai.Done {
	t.Helper()
	d, ok := evs[len(evs)-1].(ai.Done)
	require.True(t, ok)
	return d
}

func toolFrames(args ...string) [][2]string {
	f := [][2]string{{"content_block_start", `{"index":0,"content_block":{"type":"tool_use","id":"c1","name":"Bash","input":{}}}`}}
	for _, a := range args {
		b, _ := json.Marshal(a)
		f = append(f, [2]string{"content_block_delta", `{"index":0,"delta":{"type":"input_json_delta","partial_json":` + string(b) + `}}`})
	}
	return append(f, [2]string{"content_block_stop", `{"index":0}`})
}

func TestStreamToolArgsValidation(t *testing.T) {
	req := ai.ChatRequest{Tools: []ai.Tool{{Name: "bash"}}}
	stop := [2]string{"message_stop", `{}`}
	for name, args := range map[string][]string{
		"truncated json": {`{"cmd":`},
		"array":          {`[1]`},
		"scalar":         {`"x"`},
		"trailing":       {`{} {}`},
	} {
		t.Run(name, func(t *testing.T) {
			evs := streamOf(t, req, append(toolFrames(args...), stop)...)
			for _, ev := range evs {
				_, isCall := ev.(ai.ToolCallEvent)
				assert.False(t, isCall, "no tool call for malformed args")
			}
			d := lastDone(t, evs)
			require.ErrorIs(t, d.Err, sse.ErrToolArgs)
			assert.NotContains(t, d.Err.Error(), "cmd")
		})
	}
	for name, args := range map[string][]string{"none": nil, "blank": {"  "}} {
		t.Run("empty "+name, func(t *testing.T) {
			evs := streamOf(t, req, append(toolFrames(args...), stop)...)
			call, ok := evs[0].(ai.ToolCallEvent)
			require.True(t, ok)
			assert.JSONEq(t, `{}`, string(call.Call.Args))
			assert.Equal(t, ai.Done{}, lastDone(t, evs))
		})
	}
}

func TestStreamToolArgsTooLarge(t *testing.T) {
	chunk := strings.Repeat("a", 1<<20)
	args := []string{`{"k":"`}
	for i := 0; i < 5; i++ {
		args = append(args, chunk)
	}
	evs := streamOf(t, ai.ChatRequest{Tools: []ai.Tool{{Name: "bash"}}}, append(toolFrames(args...), [2]string{"message_stop", `{}`})...)
	assert.ErrorIs(t, lastDone(t, evs).Err, sse.ErrToolArgsSize)
}

func TestStreamProtocolErrors(t *testing.T) {
	for name, frames := range map[string][][2]string{
		"malformed delta":         {{"content_block_delta", `{"index":`}},
		"malformed message_start": {{"message_start", `nope`}},
		"tool without id":         {{"content_block_start", `{"index":0,"content_block":{"type":"tool_use","name":"Bash"}}`}},
		"open tool at stop":       {{"content_block_start", `{"index":0,"content_block":{"type":"tool_use","id":"c1","name":"Bash"}}`}, {"message_stop", `{}`}},
	} {
		t.Run(name, func(t *testing.T) {
			d := lastDone(t, streamOf(t, ai.ChatRequest{}, frames...))
			assert.ErrorIs(t, d.Err, sse.ErrProtocol)
		})
	}
}

func TestStreamUsage(t *testing.T) {
	// Prompt total = input + cache read + cache creation; later events refresh.
	evs := streamOf(t, ai.ChatRequest{},
		[2]string{"message_start", `{"message":{"usage":{"input_tokens":10,"output_tokens":1,"cache_read_input_tokens":100,"cache_creation_input_tokens":5}}}`},
		[2]string{"message_delta", `{"usage":{"output_tokens":7}}`},
		[2]string{"message_stop", `{}`})
	assert.Equal(t, []ai.Event{ai.Usage{InputTokens: 115, OutputTokens: 7}, ai.Done{}}, evs)

	// No usage supplied: none emitted.
	evs = streamOf(t, ai.ChatRequest{}, [2]string{"message_stop", `{}`})
	assert.Equal(t, []ai.Event{ai.Done{}}, evs)

	// A failure sends no usage.
	evs = streamOf(t, ai.ChatRequest{},
		[2]string{"message_start", `{"message":{"usage":{"input_tokens":10}}}`},
		[2]string{"error", `{"error":{"type":"overloaded_error"}}`})
	require.Len(t, evs, 1)
	assert.Error(t, lastDone(t, evs).Err)
}

func TestStreamErrorCodeIsNotEchoed(t *testing.T) {
	evs := streamOf(t, ai.ChatRequest{}, [2]string{"error", `{"error":{"type":"Bearer sk-secret"}}`})
	d := lastDone(t, evs)
	require.Error(t, d.Err)
	assert.NotContains(t, d.Err.Error(), "secret")
}

func TestStreamToolNameMapping(t *testing.T) {
	tools := []ai.Tool{{Name: "bash"}, {Name: "custom"}}
	start := func(name string) [2]string {
		return [2]string{"content_block_start", `{"index":0,"content_block":{"type":"tool_use","id":"c","name":"` + name + `"}}`}
	}
	for wire, want := range map[string]string{"Bash": "bash", "bash": "bash", "BASH": "bash", "custom": "custom", "Custom": "custom", "Other": "Other"} {
		evs := streamOf(t, ai.ChatRequest{Tools: tools}, start(wire), [2]string{"content_block_stop", `{"index":0}`}, [2]string{"message_stop", `{}`})
		call, ok := evs[0].(ai.ToolCallEvent)
		require.True(t, ok, wire)
		assert.Equal(t, want, call.Call.Name, wire)
	}
}

func TestNameLookupPrefersExactMatch(t *testing.T) {
	// "Read" and "reading" differ on the wire, but "READ"-style folding must
	// not hide an exact match.
	n := newNameLookup([]ai.Tool{{Name: "read"}, {Name: "Read2"}, {Name: "read2"}})
	assert.Equal(t, "read", n.local("Read"))
	assert.Equal(t, "Read2", n.local("Read2"), "exact match wins")
	assert.Equal(t, "read2", n.local("read2"), "exact match wins")
	assert.Equal(t, "READ2", n.local("READ2"), "ambiguous fold is left alone")
}

func TestBuildRequestRejectsWireNameCollisions(t *testing.T) {
	creds := aimocks.NewMockCredentialSource(t)
	creds.EXPECT().Credential(mock.Anything).Return(ai.Credential{AccessToken: testToken}, nil)
	c := New(Options{Creds: creds})
	for name, tools := range map[string][]ai.Tool{
		"alias vs canonical": {{Name: "read"}, {Name: "Read"}},
		"alias vs alias":     {{Name: "Bash"}, {Name: "bash"}},
		"duplicate":          {{Name: "x"}, {Name: "x"}},
		"empty":              {{Name: ""}},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := c.buildRequest(context.Background(), ai.ChatRequest{Model: "m", Tools: tools})
			assert.Error(t, err)
		})
	}
}

func plainChat(t *testing.T, base string, client *http.Client) *Chat {
	t.Helper()
	creds := aimocks.NewMockCredentialSource(t)
	creds.EXPECT().Credential(mock.Anything).Return(ai.Credential{AccessToken: testToken}, nil).Maybe()
	return New(Options{Creds: creds, BaseURL: base, HTTP: client})
}

func TestMalformedBaseURLIsSanitized(t *testing.T) {
	for _, base := range []string{
		"http://user:sentinel-secret@host:bad port/",
		"sentinel-secret",
		"ftp://sentinel-secret.example/",
		"http://",
		"%zzsentinel-secret",
	} {
		_, err := plainChat(t, base, nil).Stream(context.Background(), ai.ChatRequest{Model: "m"})
		require.Error(t, err, base)
		assert.ErrorIs(t, err, ErrInvalidBaseURL, base)
		assert.NotContains(t, err.Error(), "sentinel-secret", base)
	}
}

func TestTransportErrorHasNoURL(t *testing.T) {
	srv := httptest.NewServer(http.NotFoundHandler())
	base := srv.URL + "/sentinel-secret-path"
	srv.Close() // connection refused
	_, err := plainChat(t, base, nil).Stream(context.Background(), ai.ChatRequest{Model: "m"})
	require.Error(t, err)
	assert.NotContains(t, err.Error(), "sentinel-secret")
	assert.NotContains(t, err.Error(), srv.URL)
	var ue *url.Error
	assert.False(t, errors.As(err, &ue), "no *url.Error wrapper")
}

func TestTransportErrorKeepsContextIdentity(t *testing.T) {
	release := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { <-release }))
	defer srv.Close()
	defer close(release)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err := plainChat(t, srv.URL, &http.Client{Transport: &http.Transport{DisableKeepAlives: true}}).Stream(ctx, ai.ChatRequest{Model: "m"})
	assert.ErrorIs(t, err, context.Canceled)

	ctx, cancel = context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	_, err = plainChat(t, srv.URL, &http.Client{Transport: &http.Transport{DisableKeepAlives: true}}).Stream(ctx, ai.ChatRequest{Model: "m"})
	assert.ErrorIs(t, err, context.DeadlineExceeded)
	assert.NotContains(t, err.Error(), srv.URL)
}

func TestErrorCodeIsFilteredToIdentifiers(t *testing.T) {
	for name, tc := range map[string]struct{ body, want string }{
		"plain":      {`{"error":{"code":"rate_limit_exceeded","type":"x"}}`, "rate_limit_exceeded"},
		"type":       {`{"error":{"type":"rate_limit_error"}}`, "rate_limit_error"},
		"secret":     {`{"error":{"code":"Bearer sentinel-secret","type":"sentinel secret"}}`, ""},
		"uppercase":  {`{"error":{"code":"RateLimit"}}`, ""},
		"too long":   {`{"error":{"code":"` + strings.Repeat("a", 65) + `"}}`, ""},
		"newline":    {`{"error":{"code":"a\\nb"}}`, ""},
		"not json":   {"sentinel-secret", ""},
		"top-level":  {`{"code":"model_not_found"}`, "model_not_found"},
		"falls back": {`{"error":{"code":"Bad Code","type":"overloaded_error"}}`, "overloaded_error"},
	} {
		t.Run(name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(http.StatusTooManyRequests)
				io.WriteString(w, tc.body)
			}))
			defer srv.Close()
			_, err := newChat(t, srv).Stream(context.Background(), ai.ChatRequest{Model: "m"})
			var he *ai.HTTPError
			require.ErrorAs(t, err, &he)
			assert.Equal(t, 429, he.Status)
			assert.Equal(t, tc.want, he.Code)
			assert.NotContains(t, err.Error(), "sentinel")
		})
	}
}

func TestRedirectsAreNotFollowed(t *testing.T) {
	var leaked atomic.Bool
	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { leaked.Store(true) }))
	defer other.Close()
	first := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, other.URL+"/v1/messages", http.StatusTemporaryRedirect)
	}))
	defer first.Close()

	// Default client, and an injected one: neither follows.
	for name, client := range map[string]*http.Client{
		"default":  nil,
		"injected": {Transport: &http.Transport{DisableKeepAlives: true}},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := plainChat(t, first.URL, client).Stream(context.Background(), ai.ChatRequest{Model: "m"})
			var he *ai.HTTPError
			require.ErrorAs(t, err, &he)
			assert.Equal(t, http.StatusTemporaryRedirect, he.Status)
			assert.False(t, leaked.Load(), "the redirect target must never be contacted")
			assert.NotContains(t, err.Error(), other.URL)
		})
	}
}

func TestInjectedClientIsNotModified(t *testing.T) {
	client := &http.Client{}
	New(Options{Creds: aimocks.NewMockCredentialSource(t), HTTP: client})
	assert.Nil(t, client.CheckRedirect)
}

func TestStreamStopReason(t *testing.T) {
	for _, tc := range []struct {
		reason     string
		incomplete bool
	}{
		{"max_tokens", true}, {"pause_turn", true}, {"model_context_window_exceeded", true},
		{"end_turn", false}, {"tool_use", false}, {"stop_sequence", false}, {"refusal", false},
	} {
		t.Run(tc.reason, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "text/event-stream")
				writeSSE(w, "content_block_delta", `{"index":0,"delta":{"type":"text_delta","text":"x"}}`)
				writeSSE(w, "message_delta", `{"delta":{"stop_reason":"`+tc.reason+`"}}`)
				writeSSE(w, "message_stop", `{}`)
			}))
			defer srv.Close()
			ch, err := newChat(t, srv).Stream(context.Background(), ai.ChatRequest{
				Model:    "m",
				Messages: []ai.Message{{Role: ai.RoleUser, Parts: []ai.Part{ai.Text{Text: "hi"}}}},
			})
			require.NoError(t, err)
			evs := collect(t, ch)
			d, ok := evs[len(evs)-1].(ai.Done)
			require.True(t, ok)
			if tc.incomplete {
				assert.ErrorIs(t, d.Err, ai.ErrIncomplete)
			} else {
				assert.NoError(t, d.Err)
			}
		})
	}
}

func TestStreamErrorIsTyped(t *testing.T) {
	d := lastDone(t, streamOf(t, ai.ChatRequest{}, [2]string{"error", `{"error":{"type":"overloaded_error"}}`}))
	var se *ai.StreamError
	require.ErrorAs(t, d.Err, &se)
	assert.Equal(t, "overloaded_error", se.Code)
	d = lastDone(t, streamOf(t, ai.ChatRequest{}, [2]string{"error", `{"error":{"type":"Bearer sk-secret"}}`}))
	require.ErrorAs(t, d.Err, &se)
	assert.Empty(t, se.Code)
}
