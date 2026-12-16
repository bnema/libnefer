package claude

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

const testToken = "synthetic-token"

var pngMagic = []byte{0x89, 'P', 'N', 'G', 0x0D, 0x0A, 0x1A, 0x0A, 1, 2, 3}

type wireBlock struct {
	Type         string          `json:"type"`
	Text         string          `json:"text"`
	ID           string          `json:"id"`
	Name         string          `json:"name"`
	Input        json.RawMessage `json:"input"`
	ToolUseID    string          `json:"tool_use_id"`
	Content      json.RawMessage `json:"content"`
	IsError      bool            `json:"is_error"`
	CacheControl *struct {
		Type string `json:"type"`
	} `json:"cache_control"`
	Source struct {
		Type      string `json:"type"`
		MediaType string `json:"media_type"`
		Data      string `json:"data"`
	} `json:"source"`
}

type wireBody struct {
	Model     string      `json:"model"`
	MaxTokens int         `json:"max_tokens"`
	Stream    bool        `json:"stream"`
	System    []wireBlock `json:"system"`
	Messages  []struct {
		Role    string      `json:"role"`
		Content []wireBlock `json:"content"`
	} `json:"messages"`
	Tools []struct {
		Name        string          `json:"name"`
		Description string          `json:"description"`
		InputSchema json.RawMessage `json:"input_schema"`
	} `json:"tools"`
}

func build(t *testing.T, baseURL string, req ai.ChatRequest) (*http.Request, wireBody, string) {
	t.Helper()
	creds := aimocks.NewMockCredentialSource(t)
	creds.EXPECT().Credential(mock.Anything).Return(ai.Credential{Provider: ai.Claude, AccessToken: testToken}, nil)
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
		Model: "claude-sonnet-4-5",
		Messages: []ai.Message{
			{Role: ai.RoleUser, Parts: []ai.Part{ai.Text{Text: "hi"}}},
			{Role: ai.RoleAssistant, Parts: []ai.Part{ai.Text{Text: "hello"}}},
		},
	})
	assert.Equal(t, http.MethodPost, r.Method)
	assert.Equal(t, "https://api.anthropic.com/v1/messages", r.URL.String())
	assert.Equal(t, "claude-sonnet-4-5", body.Model)
	assert.Equal(t, defaultMaxTokens, body.MaxTokens)
	assert.True(t, body.Stream)
	require.Len(t, body.Messages, 2)
	assert.Equal(t, "user", body.Messages[0].Role)
	assert.Equal(t, "hi", body.Messages[0].Content[0].Text)
	assert.Equal(t, "assistant", body.Messages[1].Role)
	assert.NotContains(t, raw, testToken)
}

func TestBuildRequestSystemPrefix(t *testing.T) {
	_, body, _ := build(t, "", ai.ChatRequest{Model: "m", System: "be brief", MaxTokens: 64})
	require.Len(t, body.System, 2)
	assert.Equal(t, claudeCodeIdentity, body.System[0].Text)
	assert.Equal(t, "be brief", body.System[1].Text)
	assert.Equal(t, 64, body.MaxTokens)

	_, body, _ = build(t, "", ai.ChatRequest{Model: "m"})
	require.Len(t, body.System, 1)
	assert.Equal(t, claudeCodeIdentity, body.System[0].Text)
}

func TestBuildRequestHeaders(t *testing.T) {
	r, _, raw := build(t, "http://example.test/v1/", ai.ChatRequest{Model: "m"})
	assert.Equal(t, "http://example.test/v1/messages", r.URL.String())
	assert.Equal(t, "Bearer "+testToken, r.Header.Get("authorization"))
	assert.Equal(t, apiVersion, r.Header.Get("anthropic-version"))
	assert.Equal(t, "claude-code-20250219,oauth-2025-04-20,fine-grained-tool-streaming-2025-05-14", r.Header.Get("anthropic-beta"))
	assert.Equal(t, "true", r.Header.Get("anthropic-dangerous-direct-browser-access"))
	assert.Equal(t, "cli", r.Header.Get("x-app"))
	assert.Equal(t, "claude-cli/"+claudeCodeVersion, r.Header.Get("user-agent"))
	assert.Empty(t, r.Header.Get("x-api-key"))
	assert.NotContains(t, r.URL.String(), testToken)
	assert.NotContains(t, raw, testToken)
	for k, v := range r.Header {
		if k != "Authorization" {
			assert.NotContains(t, v, testToken, k)
		}
	}
}

func TestBuildRequestImage(t *testing.T) {
	_, body, _ := build(t, "", ai.ChatRequest{Model: "m", Messages: []ai.Message{{
		Role:  ai.RoleUser,
		Parts: []ai.Part{ai.Text{Text: "look"}, ai.Image{MIME: "image/jpeg", Data: pngMagic}},
	}}})
	img := body.Messages[0].Content[1]
	assert.Equal(t, "image", img.Type)
	assert.Equal(t, "base64", img.Source.Type)
	// Declared MIME disagrees with the bytes: the sniffed type wins.
	assert.Equal(t, "image/png", img.Source.MediaType)
	assert.Equal(t, base64.StdEncoding.EncodeToString(pngMagic), img.Source.Data)
}

func TestBuildRequestImageUnknownSignatureKeepsDeclaredMIME(t *testing.T) {
	_, body, _ := build(t, "", ai.ChatRequest{Model: "m", Messages: []ai.Message{{
		Role: ai.RoleUser, Parts: []ai.Part{ai.Image{MIME: "image/avif", Data: []byte("xyz")}},
	}}})
	assert.Equal(t, "image/avif", body.Messages[0].Content[0].Source.MediaType)
}

func TestBuildRequestToolsAliases(t *testing.T) {
	schema := json.RawMessage(`{"type":"object","properties":{}}`)
	tools := []ai.Tool{
		{Name: "bash", Description: "run", Schema: schema},
		{Name: "mcp_list_resources", Schema: schema},
		{Name: "mcp_read_resource", Schema: schema},
		{Name: "mcp__example__lookup", Schema: schema},
	}
	_, body, _ := build(t, "", ai.ChatRequest{Model: "m", Tools: tools})
	var names []string
	for _, tl := range body.Tools {
		names = append(names, tl.Name)
		assert.JSONEq(t, string(schema), string(tl.InputSchema))
	}
	assert.Equal(t, []string{"Bash", "ListMcpResourcesTool", "ReadMcpResourceTool", "mcp__example__lookup"}, names)
	assert.Equal(t, "run", body.Tools[0].Description)
	assert.Equal(t, "bash", tools[0].Name, "caller's tools must not be mutated")
}

func TestBuildRequestToolCallAndResult(t *testing.T) {
	_, body, _ := build(t, "", ai.ChatRequest{Model: "m", Messages: []ai.Message{
		{Role: ai.RoleUser, Parts: []ai.Part{ai.Text{Text: "go"}}},
		{Role: ai.RoleAssistant, Parts: []ai.Part{
			ai.ToolCall{ID: "call-1", Name: "read", Args: json.RawMessage(`{"path":"a"}`)},
			ai.ToolCall{ID: "call-2", Name: "custom"},
		}},
		{Role: ai.RoleUser, Parts: []ai.Part{
			ai.ToolResult{CallID: "call-1", Parts: []ai.Part{ai.Text{Text: "one"}, ai.Text{Text: "two"}}},
			ai.ToolResult{CallID: "call-2", IsError: true, Parts: []ai.Part{ai.Text{Text: "bad"}, ai.Image{MIME: "image/png", Data: pngMagic}}},
		}},
	}})
	use := body.Messages[1].Content
	require.Len(t, use, 2)
	assert.Equal(t, "tool_use", use[0].Type)
	assert.Equal(t, "call-1", use[0].ID)
	assert.Equal(t, "Read", use[0].Name)
	assert.JSONEq(t, `{"path":"a"}`, string(use[0].Input))
	assert.Equal(t, "custom", use[1].Name)
	assert.JSONEq(t, `{}`, string(use[1].Input))

	res := body.Messages[2].Content
	require.Len(t, res, 2)
	assert.Equal(t, "tool_result", res[0].Type)
	assert.Equal(t, use[0].ID, res[0].ToolUseID)
	assert.JSONEq(t, `"one\ntwo"`, string(res[0].Content))
	assert.False(t, res[0].IsError)
	assert.Equal(t, use[1].ID, res[1].ToolUseID)
	assert.True(t, res[1].IsError)
	var arr []wireBlock
	require.NoError(t, json.Unmarshal(res[1].Content, &arr))
	require.Len(t, arr, 2)
	assert.Equal(t, "text", arr[0].Type)
	assert.Equal(t, "image/png", arr[1].Source.MediaType)
}

func TestBuildRequestCacheBreakpoints(t *testing.T) {
	_, body, _ := build(t, "", ai.ChatRequest{
		Model: "m", System: "s",
		Tools: []ai.Tool{{Name: "a"}, {Name: "b"}},
		Messages: []ai.Message{
			{Role: ai.RoleUser, Parts: []ai.Part{ai.Text{Text: "1"}}},
			{Role: ai.RoleAssistant, Parts: []ai.Part{ai.Text{Text: "2"}}},
			{Role: ai.RoleUser, Parts: []ai.Part{ai.Text{Text: "3a"}, ai.Text{Text: "3b"}}},
		},
	})
	assert.NotNil(t, body.System[0].CacheControl)
	assert.NotNil(t, body.System[1].CacheControl)
	assert.Nil(t, body.Messages[0].Content[0].CacheControl)
	assert.Nil(t, body.Messages[2].Content[0].CacheControl)
	assert.NotNil(t, body.Messages[2].Content[1].CacheControl)
}

func TestBuildRequestErrors(t *testing.T) {
	creds := aimocks.NewMockCredentialSource(t)
	creds.EXPECT().Credential(mock.Anything).Return(ai.Credential{}, ai.ErrLoginExpired).Once()
	c := New(Options{Creds: creds})
	_, err := c.buildRequest(context.Background(), ai.ChatRequest{Model: "m"})
	assert.ErrorIs(t, err, ai.ErrLoginExpired)

	creds = aimocks.NewMockCredentialSource(t)
	creds.EXPECT().Credential(mock.Anything).Return(ai.Credential{AccessToken: testToken}, nil)
	c = New(Options{Creds: creds})
	_, err = c.buildRequest(context.Background(), ai.ChatRequest{})
	assert.Error(t, err)
	_, err = c.buildRequest(context.Background(), ai.ChatRequest{Model: "m", Messages: []ai.Message{{Role: "system"}}})
	assert.Error(t, err)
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
		"result after text":    user(ai.Text{Text: "x"}, ai.ToolResult{CallID: "c"}),
		"pointer image":        user(&ai.Image{}),
		"nil part":             user(nil),
		"nested call":          user(ai.ToolResult{CallID: "c", Parts: []ai.Part{ai.ToolCall{ID: "c", Name: "n"}}}),
		"assistant image":      asst(ai.Image{MIME: "image/png", Data: []byte{1}}),
		"empty text":           user(ai.Text{}),
		"no parts":             user(),
		"call args not object": asst(ai.ToolCall{ID: "c", Name: "n", Args: json.RawMessage(`"x"`)}),
		"call args malformed":  asst(ai.ToolCall{ID: "c", Name: "n", Args: json.RawMessage(`{`)}),
	} {
		t.Run(name, func(t *testing.T) {
			_, err := c.buildRequest(context.Background(), ai.ChatRequest{Model: "m", Messages: []ai.Message{m}})
			assert.Error(t, err)
		})
	}
}

func TestBuildRequestToolResultsFirst(t *testing.T) {
	_, body, _ := build(t, "", ai.ChatRequest{Model: "m", Messages: []ai.Message{
		{Role: ai.RoleUser, Parts: []ai.Part{
			ai.ToolResult{CallID: "c", Parts: []ai.Part{ai.Text{Text: "r"}}},
			ai.Text{Text: "next"},
		}},
	}})
	require.Len(t, body.Messages[0].Content, 2)
	assert.Equal(t, "tool_result", body.Messages[0].Content[0].Type)
	assert.Equal(t, "text", body.Messages[0].Content[1].Type)
}

func TestToolResultContentSkipsEmptyText(t *testing.T) {
	raw, err := encodeToolResultContent([]ai.Part{ai.Text{}, ai.Image{MIME: "image/png", Data: pngMagic}, ai.Text{Text: ""}})
	require.NoError(t, err)
	var arr []wireBlock
	require.NoError(t, json.Unmarshal(raw, &arr))
	require.Len(t, arr, 1)
	assert.Equal(t, "image", arr[0].Type)
}

func TestToolResultTextOnlySkipsEmptyText(t *testing.T) {
	for want, parts := range map[string][]ai.Part{
		`"a\nb"`: {ai.Text{Text: "a"}, ai.Text{}, ai.Text{Text: "b"}},
		`"a"`:    {ai.Text{}, ai.Text{Text: "a"}},
		`""`:     {ai.Text{}, ai.Text{}},
	} {
		raw, err := encodeToolResultContent(parts)
		require.NoError(t, err)
		assert.JSONEq(t, want, string(raw))
	}
}
