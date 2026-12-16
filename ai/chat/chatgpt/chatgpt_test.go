package chatgpt

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"testing"

	"bnema.dev/libnefer/ai"
	aimocks "bnema.dev/libnefer/ai/internal/mocks/ai"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
)

const (
	testToken   = "synthetic-token"
	testAccount = "acct-123"
)

type wireBody struct {
	Model             string `json:"model"`
	Store             bool   `json:"store"`
	Stream            bool   `json:"stream"`
	Instructions      string `json:"instructions"`
	ToolChoice        string `json:"tool_choice"`
	ParallelToolCalls bool   `json:"parallel_tool_calls"`
	Input             []struct {
		Type      string `json:"type"`
		Role      string `json:"role"`
		ID        string `json:"id"`
		CallID    string `json:"call_id"`
		Name      string `json:"name"`
		Arguments string `json:"arguments"`
		Output    string `json:"output"`
		Content   []struct {
			Type     string `json:"type"`
			Text     string `json:"text"`
			Detail   string `json:"detail"`
			ImageURL string `json:"image_url"`
		} `json:"content"`
	} `json:"input"`
	Tools []struct {
		Type        string          `json:"type"`
		Name        string          `json:"name"`
		Description string          `json:"description"`
		Parameters  json.RawMessage `json:"parameters"`
		Strict      bool            `json:"strict"`
	} `json:"tools"`
}

func build(t *testing.T, baseURL string, req ai.ChatRequest) (*http.Request, wireBody, string) {
	t.Helper()
	creds := aimocks.NewMockCredentialSource(t)
	creds.EXPECT().Credential(mock.Anything).Return(ai.Credential{Provider: ai.ChatGPT, AccessToken: testToken, AccountID: testAccount}, nil)
	c := New(Options{Creds: creds, BaseURL: baseURL})
	r, err := c.buildRequest(context.Background(), req)
	require.NoError(t, err)
	raw, err := io.ReadAll(r.Body)
	require.NoError(t, err)
	var body wireBody
	require.NoError(t, json.Unmarshal(raw, &body))
	return r, body, string(raw)
}

func TestBuildRequestText(t *testing.T) {
	r, body, raw := build(t, "", ai.ChatRequest{
		Model:  "gpt-5.5",
		System: "be brief",
		Messages: []ai.Message{
			{Role: ai.RoleUser, Parts: []ai.Part{ai.Text{Text: "hi"}}},
			{Role: ai.RoleAssistant, Parts: []ai.Part{ai.Text{Text: "hello"}}},
		},
	})
	assert.Equal(t, http.MethodPost, r.Method)
	assert.Equal(t, "https://chatgpt.com/backend-api/codex/responses", r.URL.String())
	assert.Equal(t, "gpt-5.5", body.Model)
	assert.Equal(t, "be brief", body.Instructions)
	assert.True(t, body.Stream)
	assert.False(t, body.Store)
	assert.True(t, body.ParallelToolCalls)
	require.Len(t, body.Input, 2)
	assert.Equal(t, "user", body.Input[0].Role)
	assert.Equal(t, "input_text", body.Input[0].Content[0].Type)
	assert.Equal(t, "hi", body.Input[0].Content[0].Text)
	assert.Equal(t, "message", body.Input[1].Type)
	assert.Equal(t, "assistant", body.Input[1].Role)
	assert.Equal(t, "msg_1", body.Input[1].ID)
	assert.Equal(t, "output_text", body.Input[1].Content[0].Type)
	assert.Equal(t, "hello", body.Input[1].Content[0].Text)
	assert.Empty(t, body.Tools)
	assert.Empty(t, body.ToolChoice)
	assert.NotContains(t, raw, testToken)
}

func TestBuildRequestHeaders(t *testing.T) {
	r, _, raw := build(t, "http://example.test/", ai.ChatRequest{Model: "m"})
	assert.Equal(t, "http://example.test/codex/responses", r.URL.String())
	assert.Equal(t, "Bearer "+testToken, r.Header.Get("authorization"))
	assert.Equal(t, testAccount, r.Header.Get("chatgpt-account-id"))
	assert.Equal(t, "codex_cli_rs", r.Header.Get("originator"))
	assert.Equal(t, "codex_cli_rs/0.0.0", r.Header.Get("user-agent"))
	assert.Equal(t, "responses=experimental", r.Header.Get("openai-beta"))
	assert.Equal(t, "text/event-stream", r.Header.Get("accept"))
	assert.NotContains(t, r.URL.String(), testToken)
	assert.NotContains(t, raw, testToken)
	for k, v := range r.Header {
		if k != "Authorization" {
			assert.NotContains(t, v, testToken, k)
		}
	}
}

func TestBuildRequestNoAccountID(t *testing.T) {
	creds := aimocks.NewMockCredentialSource(t)
	creds.EXPECT().Credential(mock.Anything).Return(ai.Credential{AccessToken: testToken}, nil)
	r, err := New(Options{Creds: creds}).buildRequest(context.Background(), ai.ChatRequest{Model: "m"})
	require.NoError(t, err)
	assert.Empty(t, r.Header.Values("chatgpt-account-id"))
}

func TestBuildRequestImage(t *testing.T) {
	data := []byte("png-bytes")
	_, body, _ := build(t, "", ai.ChatRequest{Model: "m", Messages: []ai.Message{{
		Role:  ai.RoleUser,
		Parts: []ai.Part{ai.Text{Text: "look"}, ai.Image{MIME: "image/png", Data: data}},
	}}})
	img := body.Input[0].Content[1]
	assert.Equal(t, "input_image", img.Type)
	assert.Equal(t, "auto", img.Detail)
	assert.Equal(t, "data:image/png;base64,"+base64.StdEncoding.EncodeToString(data), img.ImageURL)
}

func TestBuildRequestTools(t *testing.T) {
	strict := json.RawMessage(`{"type":"object","properties":{"path":{"type":"string"}},"required":["path"],"additionalProperties":false}`)
	loose := json.RawMessage(`{"type":"object","properties":{"path":{"type":"string"}}}`)
	_, body, _ := build(t, "", ai.ChatRequest{Model: "m", Tools: []ai.Tool{
		{Name: "read", Description: "read a file", Schema: strict},
		{Name: "write", Schema: loose},
		{Name: "noschema"},
	}})
	assert.Equal(t, "auto", body.ToolChoice)
	require.Len(t, body.Tools, 3)
	assert.Equal(t, "function", body.Tools[0].Type)
	assert.Equal(t, "read", body.Tools[0].Name)
	assert.Equal(t, "read a file", body.Tools[0].Description)
	assert.JSONEq(t, string(strict), string(body.Tools[0].Parameters))
	assert.True(t, body.Tools[0].Strict)
	assert.False(t, body.Tools[1].Strict)
	assert.JSONEq(t, `{"type":"object","properties":{}}`, string(body.Tools[2].Parameters))
	assert.False(t, body.Tools[2].Strict)
}

func TestBuildRequestToolCallAndResult(t *testing.T) {
	data := []byte("png-bytes")
	_, body, _ := build(t, "", ai.ChatRequest{Model: "m", Messages: []ai.Message{
		{Role: ai.RoleUser, Parts: []ai.Part{ai.Text{Text: "go"}}},
		{Role: ai.RoleAssistant, Parts: []ai.Part{
			ai.ToolCall{ID: "call_1", Name: "read", Args: json.RawMessage(`{"path":"a"}`)},
			ai.ToolCall{ID: "call_2", Name: "shot"},
			ai.ToolCall{ID: "call_3", Name: "ls"},
		}},
		{Role: ai.RoleUser, Parts: []ai.Part{
			ai.ToolResult{CallID: "call_1", Parts: []ai.Part{ai.Text{Text: "one"}, ai.Text{Text: "two"}}},
			ai.ToolResult{CallID: "call_2", Parts: []ai.Part{ai.Text{Text: "see below"}}},
			ai.ToolResult{CallID: "call_3", IsError: true, Parts: []ai.Part{ai.Text{Text: "bad"}}},
			ai.Text{Text: "Tool output included the following image content:"},
			ai.Image{MIME: "image/png", Data: data},
		}},
	}})
	require.Len(t, body.Input, 8)
	assert.Equal(t, "function_call", body.Input[1].Type)
	assert.Equal(t, "call_1", body.Input[1].CallID)
	assert.Equal(t, "read", body.Input[1].Name)
	assert.JSONEq(t, `{"path":"a"}`, body.Input[1].Arguments)
	assert.JSONEq(t, `{}`, body.Input[2].Arguments)

	out := body.Input[4:7]
	for i, id := range []string{"call_1", "call_2", "call_3"} {
		assert.Equal(t, "function_call_output", out[i].Type)
		assert.Equal(t, id, out[i].CallID)
		assert.Equal(t, body.Input[1+i].CallID, out[i].CallID, "matches function_call")
	}
	assert.Equal(t, "one\ntwo", out[0].Output)
	assert.Equal(t, "see below", out[1].Output)
	assert.Equal(t, "bad", out[2].Output)
	// Mirrored image goes into a following user message.
	last := body.Input[7]
	assert.Equal(t, "user", last.Role)
	assert.Equal(t, "input_image", last.Content[1].Type)
}

func TestBuildRequestErrors(t *testing.T) {
	creds := aimocks.NewMockCredentialSource(t)
	creds.EXPECT().Credential(mock.Anything).Return(ai.Credential{}, ai.ErrLoginExpired).Once()
	_, err := New(Options{Creds: creds}).buildRequest(context.Background(), ai.ChatRequest{Model: "m"})
	assert.ErrorIs(t, err, ai.ErrLoginExpired)

	creds = aimocks.NewMockCredentialSource(t)
	creds.EXPECT().Credential(mock.Anything).Return(ai.Credential{}, nil).Once()
	_, err = New(Options{Creds: creds}).buildRequest(context.Background(), ai.ChatRequest{Model: "m"})
	assert.ErrorIs(t, err, ai.ErrNotLoggedIn)

	creds = aimocks.NewMockCredentialSource(t)
	creds.EXPECT().Credential(mock.Anything).Return(ai.Credential{AccessToken: testToken}, nil)
	c := New(Options{Creds: creds})
	_, err = c.buildRequest(context.Background(), ai.ChatRequest{})
	assert.Error(t, err)
	_, err = c.buildRequest(context.Background(), ai.ChatRequest{Model: "m", Messages: []ai.Message{{Role: "system"}}})
	assert.Error(t, err)
}

func TestBuildRequestRejectsToolResultImages(t *testing.T) {
	creds := aimocks.NewMockCredentialSource(t)
	creds.EXPECT().Credential(mock.Anything).Return(ai.Credential{AccessToken: testToken}, nil)
	_, err := New(Options{Creds: creds}).buildRequest(context.Background(), ai.ChatRequest{Model: "m", Messages: []ai.Message{
		{Role: ai.RoleUser, Parts: []ai.Part{ai.ToolResult{CallID: "c", Parts: []ai.Part{ai.Image{MIME: "image/png", Data: []byte{1}}}}}},
	}})
	require.ErrorIs(t, err, ai.ErrUnsupported)
	assert.NotContains(t, err.Error(), "following message")
}

func TestBuildRequestRejectsMalformedMessages(t *testing.T) {
	creds := aimocks.NewMockCredentialSource(t)
	creds.EXPECT().Credential(mock.Anything).Return(ai.Credential{AccessToken: testToken}, nil)
	c := New(Options{Creds: creds})
	user := func(p ...ai.Part) ai.Message { return ai.Message{Role: ai.RoleUser, Parts: p} }
	asst := func(p ...ai.Part) ai.Message { return ai.Message{Role: ai.RoleAssistant, Parts: p} }
	for name, m := range map[string]ai.Message{
		"call from user":       user(ai.ToolCall{ID: "c", Name: "n"}),
		"result from model":    asst(ai.ToolResult{CallID: "c"}),
		"pointer text":         user(&ai.Text{Text: "x"}),
		"nil part":             user(nil),
		"nested call":          user(ai.ToolResult{CallID: "c", Parts: []ai.Part{ai.ToolCall{ID: "c", Name: "n"}}}),
		"assistant image":      asst(ai.Image{MIME: "image/png", Data: []byte{1}}),
		"call args not object": asst(ai.ToolCall{ID: "c", Name: "n", Args: json.RawMessage(`[1]`)}),
		"call args malformed":  asst(ai.ToolCall{ID: "c", Name: "n", Args: json.RawMessage(`{`)}),
	} {
		t.Run(name, func(t *testing.T) {
			_, err := c.buildRequest(context.Background(), ai.ChatRequest{Model: "m", Messages: []ai.Message{m}})
			assert.Error(t, err)
		})
	}
}

func TestBuildRequestStoreIsExplicitlyFalse(t *testing.T) {
	_, _, raw := build(t, "", ai.ChatRequest{Model: "m"})
	var fields map[string]json.RawMessage
	require.NoError(t, json.Unmarshal([]byte(raw), &fields))
	store, present := fields["store"]
	require.True(t, present, "store must be sent, not omitted")
	assert.JSONEq(t, `false`, string(store))
	assert.JSONEq(t, `true`, string(fields["stream"]))
	assert.JSONEq(t, `true`, string(fields["parallel_tool_calls"]))
}

func TestBuildRequestOmitsMaxTokensAndErrorFlag(t *testing.T) {
	_, _, raw := build(t, "", ai.ChatRequest{Model: "m", MaxTokens: 123, Messages: []ai.Message{
		{Role: ai.RoleUser, Parts: []ai.Part{ai.ToolResult{CallID: "c", IsError: true, Parts: []ai.Part{ai.Text{Text: "x"}}}}},
	}})
	assert.NotContains(t, raw, "max_output_tokens")
	assert.NotContains(t, raw, "max_tokens")
	assert.NotContains(t, raw, "is_error")
}
