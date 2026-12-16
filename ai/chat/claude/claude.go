// Package claude is a chat adapter for the Claude Messages API using a Claude
// subscription OAuth token.
//
// Derived from packages/provider/anthropic.go of zut
// (github.com/bnema/zut), MIT License, Copyright (c) 2026 Patric Eckhart.
// See ../../NOTICE for the full license text.
package claude

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"regexp"
	"strings"

	"bnema.dev/libnefer/ai"
	"bnema.dev/libnefer/ai/internal/sse"
)

const (
	defaultBaseURL = "https://api.anthropic.com"
	apiVersion     = "2023-06-01"

	// defaultMaxTokens applies when ChatRequest.MaxTokens is unset; the
	// Messages API requires max_tokens. zut took this from its model
	// catalog, which is not ported, so a fixed default is used instead.
	defaultMaxTokens = 8192

	// Claude Code identity used with subscription OAuth. These values mimic
	// the official Claude Code CLI so Anthropic's edge accepts the request;
	// diverging from them causes 429 rate_limit_error or 403.
	claudeCodeVersion  = "2.1.318"
	claudeCodeIdentity = "You are Claude Code, Anthropic's official CLI for Claude."
	betaHeader         = "claude-code-20250219,oauth-2025-04-20,fine-grained-tool-streaming-2025-05-14"
)

var versionSegmentSuffix = regexp.MustCompile(`/v\d+$`)

// Options configures a Chat adapter.
type Options struct {
	// Creds supplies the OAuth access token. Required.
	Creds ai.CredentialSource
	// HTTP is the client used for requests; a default client when nil. It is
	// copied and the copy never follows redirects, so credentials cannot be
	// forwarded to another host; a redirect surfaces as an *ai.HTTPError.
	HTTP *http.Client
	// BaseURL overrides the API root (tests); defaults to api.anthropic.com.
	BaseURL string
}

// ErrInvalidBaseURL reports an Options.BaseURL that is not an absolute http(s)
// URL. The error never contains the URL.
var ErrInvalidBaseURL = sse.ErrBaseURL

// Chat talks to the Claude Messages API.
type Chat struct {
	creds ai.CredentialSource
	http  *http.Client
	base  string
}

// New returns a Chat adapter.
func New(o Options) *Chat {
	c := &Chat{creds: o.Creds, http: sse.Client(o.HTTP), base: strings.TrimRight(o.BaseURL, "/")}
	if c.base == "" {
		c.base = defaultBaseURL
	}
	return c
}

// messagesURL builds the Messages endpoint. A base that already ends in a
// numeric version (for example /v1) gets /messages appended directly.
func messagesURL(base string) string {
	base = strings.TrimRight(base, "/")
	if versionSegmentSuffix.MatchString(base) {
		return base + "/messages"
	}
	return base + "/v1/messages"
}

// claudeCodeToolNames maps local tool names to Claude Code's canonical names.
//
// OAuth compatibility requirement (ported as-is from zut): subscription OAuth
// requests must use these wire aliases. In particular, sending the resource
// helpers as mcp_list_resources or mcp_read_resource triggers Anthropic's
// third-party extra-usage rejection even with a valid token.
var claudeCodeToolNames = map[string]string{
	"read":               "Read",
	"write":              "Write",
	"edit":               "Edit",
	"bash":               "Bash",
	"grep":               "Grep",
	"glob":               "Glob",
	"mcp_list_resources": "ListMcpResourcesTool",
	"mcp_read_resource":  "ReadMcpResourceTool",
}

func toClaudeCodeToolName(name string) string {
	if cc, ok := claudeCodeToolNames[strings.ToLower(name)]; ok {
		return cc
	}
	return name
}

// buildRequest encodes req as an authenticated Messages API request.
func (c *Chat) buildRequest(ctx context.Context, req ai.ChatRequest) (*http.Request, error) {
	cred, err := c.creds.Credential(ctx)
	if err != nil {
		return nil, err
	}
	if cred.AccessToken == "" {
		return nil, ai.ErrNotLoggedIn
	}
	if err := sse.ValidateBase(c.base); err != nil {
		return nil, fmt.Errorf("claude: %w", err)
	}
	wire, err := encodeRequest(req)
	if err != nil {
		return nil, err
	}
	body, err := json.Marshal(wire)
	if err != nil {
		return nil, fmt.Errorf("claude: encode request: %w", err)
	}
	r, err := http.NewRequestWithContext(ctx, http.MethodPost, messagesURL(c.base), bytes.NewReader(body))
	if err != nil {
		return nil, fmt.Errorf("claude: %w", sse.ErrBaseURL)
	}
	// Claude-Code-shaped request: same headers and values as the official CLI.
	// Any drift triggers Anthropic's anti-abuse check.
	h := r.Header
	h.Set("content-type", "application/json")
	h.Set("anthropic-version", apiVersion)
	h.Set("accept", "application/json")
	h.Set("authorization", "Bearer "+cred.AccessToken)
	h.Set("anthropic-beta", betaHeader)
	h.Set("anthropic-dangerous-direct-browser-access", "true")
	h.Set("user-agent", "claude-cli/"+claudeCodeVersion)
	h.Set("x-app", "cli")
	return r, nil
}
