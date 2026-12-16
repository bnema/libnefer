// Package chatgpt is a chat adapter for the ChatGPT Codex Responses API using
// a ChatGPT subscription OAuth token.
//
// Derived from packages/provider/openai_codex.go of zut
// (github.com/bnema/zut), MIT License, Copyright (c) 2026 Patric Eckhart.
// See ../../NOTICE for the full license text.
package chatgpt

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"

	"bnema.dev/libnefer/ai"
	"bnema.dev/libnefer/ai/internal/sse"
)

const (
	defaultBaseURL = "https://chatgpt.com/backend-api"
	responsesPath  = "/codex/responses"

	// The ChatGPT Codex backend load-sheds requests from client identities it
	// does not recognise: unknown originator/user-agent pairs get "servers are
	// currently overloaded" stream errors while Codex CLI requests succeed.
	// zut sends the Codex CLI identity for every model; kept as is.
	originator = "codex_cli_rs"
	userAgent  = "codex_cli_rs/0.0.0"
)

// Options configures a Chat adapter.
type Options struct {
	// Creds supplies the OAuth access token and ChatGPT account id. Required.
	Creds ai.CredentialSource
	// HTTP is the client used for requests; a default client when nil. It is
	// copied and the copy never follows redirects, so credentials cannot be
	// forwarded to another host; a redirect surfaces as an *ai.HTTPError.
	HTTP *http.Client
	// BaseURL overrides the API root (tests); the Codex responses path is
	// appended. Defaults to https://chatgpt.com/backend-api.
	BaseURL string
}

// ErrInvalidBaseURL reports an Options.BaseURL that is not an absolute http(s)
// URL. The error never contains the URL.
var ErrInvalidBaseURL = sse.ErrBaseURL

// Chat talks to the ChatGPT Codex Responses API.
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

// buildRequest encodes req as an authenticated Responses API request.
func (c *Chat) buildRequest(ctx context.Context, req ai.ChatRequest) (*http.Request, error) {
	cred, err := c.creds.Credential(ctx)
	if err != nil {
		return nil, err
	}
	if cred.AccessToken == "" {
		return nil, ai.ErrNotLoggedIn
	}
	if err := sse.ValidateBase(c.base); err != nil {
		return nil, fmt.Errorf("chatgpt: %w", err)
	}
	wire, err := encodeRequest(req)
	if err != nil {
		return nil, err
	}
	body, err := json.Marshal(wire)
	if err != nil {
		return nil, fmt.Errorf("chatgpt: encode request: %w", err)
	}
	r, err := http.NewRequestWithContext(ctx, http.MethodPost, c.base+responsesPath, bytes.NewReader(body))
	if err != nil {
		return nil, fmt.Errorf("chatgpt: %w", sse.ErrBaseURL)
	}
	h := r.Header
	h.Set("authorization", "Bearer "+cred.AccessToken)
	h.Set("openai-beta", "responses=experimental")
	if cred.AccountID != "" {
		h.Set("chatgpt-account-id", cred.AccountID)
	}
	h.Set("originator", originator)
	h.Set("user-agent", userAgent)
	h.Set("content-type", "application/json")
	h.Set("accept", "text/event-stream")
	return r, nil
}
