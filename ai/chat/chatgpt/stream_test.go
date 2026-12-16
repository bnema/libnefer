package chatgpt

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
			writeSSE(w, `{"type":"response.output_item.added","output_index":0,"item":{"type":"reasoning","id":"rs_1"}}`)
			writeSSE(w, `{"type":"response.output_item.done","output_index":0,"item":{"type":"reasoning","id":"rs_1"}}`)
			// Two calls whose argument fragments interleave.
			writeSSE(w, `{"type":"response.output_item.added","output_index":1,"item":{"type":"function_call","id":"fc_1","call_id":"call_1","name":"read","arguments":""}}`)
			writeSSE(w, `{"type":"response.output_item.added","output_index":2,"item":{"type":"function_call","id":"fc_2","call_id":"call_2","name":"ls"}}`)
			writeSSE(w, `{"type":"response.function_call_arguments.delta","output_index":1,"delta":"{\"path\""}`)
			writeSSE(w, `{"type":"response.function_call_arguments.delta","output_index":2,"delta":"{\"dir\""}`)
			writeSSE(w, `{"type":"response.function_call_arguments.delta","output_index":1,"delta":":\"a\"}"}`)
			writeSSE(w, `{"type":"response.function_call_arguments.delta","output_index":2,"delta":":\"/\"}"}`)
			writeSSE(w, `{"type":"response.output_item.done","output_index":2,"item":{"type":"function_call","call_id":"call_2","name":"ls","arguments":"{\"dir\":\"/\"}"}}`)
			writeSSE(w, `{"type":"response.output_item.done","output_index":1,"item":{"type":"function_call","call_id":"call_1","name":"read","arguments":"{\"path\":\"a\"}"}}`)
			writeSSE(w, `{"type":"response.completed","response":{"usage":{"input_tokens":3,"output_tokens":4}}}`)
			return
		}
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
	<-reqs

	require.Len(t, evs, 4)
	byID := map[string]ai.ToolCall{}
	for _, ev := range evs[:2] {
		call, ok := ev.(ai.ToolCallEvent)
		require.True(t, ok)
		byID[call.Call.ID] = call.Call
	}
	require.Len(t, byID, 2)
	assert.Equal(t, "read", byID["call_1"].Name)
	assert.JSONEq(t, `{"path":"a"}`, string(byID["call_1"].Args))
	assert.Equal(t, "ls", byID["call_2"].Name)
	assert.JSONEq(t, `{"dir":"/"}`, string(byID["call_2"].Args))
	assert.Equal(t, ai.Usage{InputTokens: 3, OutputTokens: 4}, evs[2])
	assert.Equal(t, ai.Done{}, evs[3])

	// Replay both calls and both results.
	req.Messages = append(req.Messages,
		ai.Message{Role: ai.RoleAssistant, Parts: []ai.Part{byID["call_1"], byID["call_2"]}},
		ai.Message{Role: ai.RoleUser, Parts: []ai.Part{
			ai.ToolResult{CallID: "call_1", Parts: []ai.Part{ai.Text{Text: "files"}}},
			ai.ToolResult{CallID: "call_2", IsError: true, Parts: []ai.Part{ai.Text{Text: "denied"}}},
		}},
	)
	ch, err = c.Stream(context.Background(), req)
	require.NoError(t, err)
	evs = collect(t, ch)
	assert.Equal(t, ai.TextDelta{Text: "done"}, evs[0])
	assert.Equal(t, ai.Done{}, evs[len(evs)-1])

	second := <-reqs
	require.Len(t, second.Input, 5)
	for i, want := range []struct{ typ, id string }{{"function_call", "call_1"}, {"function_call", "call_2"}, {"function_call_output", "call_1"}, {"function_call_output", "call_2"}} {
		assert.Equal(t, want.typ, second.Input[1+i].Type)
		assert.Equal(t, want.id, second.Input[1+i].CallID)
	}
	assert.Equal(t, "read", second.Input[1].Name)
	assert.Equal(t, "ls", second.Input[2].Name)
	assert.Equal(t, "files", second.Input[3].Output)
	// The Codex function_call_output has no error flag: IsError is not encoded.
	assert.Equal(t, "denied", second.Input[4].Output)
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
	// The handler must not depend on the server noticing the client's close
	// (it only watches the connection once the request body is consumed), so
	// the test releases it explicitly before srv.Close waits for it.
	release := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		for i := 0; i < 100; i++ {
			writeSSE(w, `{"type":"response.output_text.delta","output_index":0,"delta":"x"}`)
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

// streamOf serves the given SSE payloads and returns the events of a Stream call.
func streamOf(t *testing.T, frames ...string) []ai.Event {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		for _, f := range frames {
			writeSSE(w, f)
		}
	}))
	defer srv.Close()
	ch, err := newChat(t, srv).Stream(context.Background(), ai.ChatRequest{Model: "m"})
	require.NoError(t, err)
	return collect(t, ch)
}

func lastDone(t *testing.T, evs []ai.Event) ai.Done {
	t.Helper()
	d, ok := evs[len(evs)-1].(ai.Done)
	require.True(t, ok)
	return d
}

const (
	fcAdded = `{"type":"response.output_item.added","output_index":0,"item":{"type":"function_call","call_id":"c1","name":"read"}}`
	done    = `{"type":"response.completed","response":{"status":"completed"}}`
)

func fcDelta(s string) string {
	b, _ := json.Marshal(s)
	return `{"type":"response.function_call_arguments.delta","output_index":0,"delta":` + string(b) + `}`
}

func fcDone(args string) string {
	b, _ := json.Marshal(args)
	return `{"type":"response.output_item.done","output_index":0,"item":{"type":"function_call","call_id":"c1","name":"read","arguments":` + string(b) + `}}`
}

func TestStreamToolArgsValidation(t *testing.T) {
	for name, args := range map[string]string{
		"truncated json": `{"path":`,
		"array":          `[1]`,
		"scalar":         `"x"`,
		"trailing":       `{} {}`,
	} {
		t.Run(name, func(t *testing.T) {
			evs := streamOf(t, fcAdded, fcDelta(args), fcDone(""), done)
			for _, ev := range evs {
				_, isCall := ev.(ai.ToolCallEvent)
				assert.False(t, isCall, "no tool call for malformed args")
			}
			d := lastDone(t, evs)
			require.ErrorIs(t, d.Err, sse.ErrToolArgs)
			assert.NotContains(t, d.Err.Error(), "path")
		})
	}
	for name, frames := range map[string][]string{
		"none":  {fcAdded, fcDone(""), done},
		"blank": {fcAdded, fcDelta(" "), fcDone(""), done},
	} {
		t.Run("empty "+name, func(t *testing.T) {
			evs := streamOf(t, frames...)
			call, ok := evs[0].(ai.ToolCallEvent)
			require.True(t, ok)
			assert.JSONEq(t, `{}`, string(call.Call.Args))
		})
	}
}

func TestStreamToolArgsReconcile(t *testing.T) {
	// The complete final arguments win when no deltas were streamed.
	evs := streamOf(t, fcAdded, fcDone(`{"a":1}`), done)
	assert.JSONEq(t, `{"a":1}`, string(evs[0].(ai.ToolCallEvent).Call.Args))
	// Identical deltas and final agree.
	evs = streamOf(t, fcAdded, fcDelta(`{"a":`), fcDelta(`1}`), fcDone(`{"a":1}`), done)
	assert.JSONEq(t, `{"a":1}`, string(evs[0].(ai.ToolCallEvent).Call.Args))
	// A mismatch is an error and yields no call.
	evs = streamOf(t, fcAdded, fcDelta(`{"a":1}`), fcDone(`{"a":2}`), done)
	assert.ErrorIs(t, lastDone(t, evs).Err, sse.ErrProtocol)
	for _, ev := range evs {
		_, isCall := ev.(ai.ToolCallEvent)
		assert.False(t, isCall)
	}
}

func TestStreamToolArgsTooLarge(t *testing.T) {
	big := strings.Repeat("a", 5<<20)
	evs := streamOf(t, fcAdded, fcDelta(big), done)
	assert.ErrorIs(t, lastDone(t, evs).Err, sse.ErrToolArgsSize)
	evs = streamOf(t, fcAdded, fcDone(big), done)
	assert.ErrorIs(t, lastDone(t, evs).Err, sse.ErrToolArgsSize)
}

func TestStreamProtocolErrors(t *testing.T) {
	for name, frames := range map[string][]string{
		"malformed event":   {`{"type":"response.output_text.delta","delta":`},
		"not json":          {`oops`},
		"call without id":   {`{"type":"response.output_item.added","output_index":0,"item":{"type":"function_call","name":"read"}}`},
		"open call at done": {fcAdded, done},
	} {
		t.Run(name, func(t *testing.T) {
			assert.ErrorIs(t, lastDone(t, streamOf(t, frames...)).Err, sse.ErrProtocol)
		})
	}
}

func TestStreamTerminalStatus(t *testing.T) {
	d := lastDone(t, streamOf(t, `{"type":"response.incomplete","response":{"status":"incomplete","incomplete_details":{"reason":"max_output_tokens"}}}`))
	require.ErrorIs(t, d.Err, ai.ErrIncomplete)
	assert.Contains(t, d.Err.Error(), "max_output_tokens")
	assert.NotErrorIs(t, d.Err, io.ErrUnexpectedEOF)

	d = lastDone(t, streamOf(t, `{"type":"response.incomplete","response":{"incomplete_details":{"reason":"Bearer secret"}}}`))
	require.ErrorIs(t, d.Err, ai.ErrIncomplete)
	assert.NotContains(t, d.Err.Error(), "secret")

	d = lastDone(t, streamOf(t, `{"type":"response.completed","response":{"status":"failed"}}`))
	assert.ErrorIs(t, d.Err, ErrNotCompleted)
	d = lastDone(t, streamOf(t, `{"type":"response.done","response":{"status":"cancelled"}}`))
	assert.ErrorIs(t, d.Err, ErrNotCompleted)
}

func TestStreamUsageOnlyWhenSupplied(t *testing.T) {
	evs := streamOf(t, `{"type":"response.completed","response":{}}`)
	assert.Equal(t, []ai.Event{ai.Done{}}, evs)
	evs = streamOf(t, `{"type":"response.completed","response":{"usage":{"input_tokens":0,"output_tokens":0}}}`)
	assert.Equal(t, []ai.Event{ai.Usage{}, ai.Done{}}, evs)
	// Failures send no usage.
	evs = streamOf(t, `{"type":"error","error":{"code":"x"}}`)
	require.Len(t, evs, 1)
}

func TestStreamErrorCodeIsNotEchoed(t *testing.T) {
	d := lastDone(t, streamOf(t, `{"type":"error","error":{"code":"Bearer sk-secret"}}`))
	require.Error(t, d.Err)
	assert.NotContains(t, d.Err.Error(), "secret")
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
		http.Redirect(w, r, other.URL+"/codex/responses", http.StatusTemporaryRedirect)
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

func TestStreamFunctionCallDoneWithoutAdded(t *testing.T) {
	evs := streamOf(t, fcDone(`{"path":"a"}`), done)
	call, ok := evs[0].(ai.ToolCallEvent)
	require.True(t, ok)
	assert.Equal(t, "c1", call.Call.ID)
	assert.Equal(t, "read", call.Call.Name)
	assert.JSONEq(t, `{"path":"a"}`, string(call.Call.Args))
	require.NoError(t, lastDone(t, evs).Err)

	for name, item := range map[string]string{
		"no call_id": `{"type":"function_call","name":"read","arguments":"{}"}`,
		"no name":    `{"type":"function_call","call_id":"c1","arguments":"{}"}`,
	} {
		t.Run(name, func(t *testing.T) {
			evs := streamOf(t, `{"type":"response.output_item.done","output_index":0,"item":`+item+`}`, done)
			require.ErrorIs(t, lastDone(t, evs).Err, sse.ErrProtocol)
		})
	}
}

func TestStreamErrorIsTyped(t *testing.T) {
	d := lastDone(t, streamOf(t, `{"type":"error","error":{"code":"rate_limit_exceeded"}}`))
	var se *ai.StreamError
	require.ErrorAs(t, d.Err, &se)
	assert.Equal(t, "rate_limit_exceeded", se.Code)
	d = lastDone(t, streamOf(t, `{"type":"error","error":{"code":"Bearer sk-secret"}}`))
	require.ErrorAs(t, d.Err, &se)
	assert.Empty(t, se.Code)
}

func TestStreamFailedResponseIsTyped(t *testing.T) {
	d := lastDone(t, streamOf(t, `{"type":"response.failed","response":{"error":{"code":"model_not_available"}}}`))
	var se *ai.StreamError
	require.ErrorAs(t, d.Err, &se)
	assert.Equal(t, "model_not_available", se.Code)
}

func TestStreamFunctionCallDoneIdentity(t *testing.T) {
	// Repeated done, with and without a prior added.
	for name, frames := range map[string][]string{
		"repeated after added": {fcAdded, fcDone("{}"), fcDone("{}"), done},
		"repeated no added":    {fcDone("{}"), fcDone("{}"), done},
		"different call_id": {fcAdded,
			`{"type":"response.output_item.done","output_index":0,"item":{"type":"function_call","call_id":"other","name":"read","arguments":"{}"}}`, done},
	} {
		t.Run(name, func(t *testing.T) {
			require.ErrorIs(t, lastDone(t, streamOf(t, frames...)).Err, sse.ErrProtocol)
		})
	}
}
