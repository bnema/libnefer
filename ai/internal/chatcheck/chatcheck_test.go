package chatcheck

import (
	"testing"

	"bnema.dev/libnefer/ai"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func user(p ...ai.Part) ai.Message      { return ai.Message{Role: ai.RoleUser, Parts: p} }
func assistant(p ...ai.Part) ai.Message { return ai.Message{Role: ai.RoleAssistant, Parts: p} }

func TestMessagesValid(t *testing.T) {
	img := ai.Image{MIME: "image/png", Data: []byte{1}}
	require.NoError(t, Messages([]ai.Message{
		user(ai.Text{Text: "go"}, img),
		assistant(ai.Text{Text: "ok"}, ai.ToolCall{ID: "c", Name: "n"}),
		user(ai.ToolResult{CallID: "c", Parts: []ai.Part{ai.Text{Text: "r"}, img}}, ai.Text{Text: "more"}, img),
	}, true))
	require.NoError(t, Messages(nil, true))
	// Tool-call-only and tool-result-only messages are valid.
	require.NoError(t, Messages([]ai.Message{
		assistant(ai.ToolCall{ID: "c", Name: "n"}),
		user(ai.ToolResult{CallID: "c"}),
	}, true))
}

func TestMessagesInvalid(t *testing.T) {
	for name, tc := range map[string]struct {
		msgs  []ai.Message
		first bool
	}{
		"no parts":             {[]ai.Message{user()}, false},
		"empty text":           {[]ai.Message{user(ai.Text{})}, false},
		"all empty texts":      {[]ai.Message{assistant(ai.Text{}, ai.Text{})}, false},
		"unknown role":         {[]ai.Message{{Role: "system"}}, false},
		"tool call from user":  {[]ai.Message{user(ai.ToolCall{ID: "c", Name: "n"})}, false},
		"result from model":    {[]ai.Message{assistant(ai.ToolResult{CallID: "c"})}, false},
		"call without id":      {[]ai.Message{assistant(ai.ToolCall{Name: "n"})}, false},
		"call without name":    {[]ai.Message{assistant(ai.ToolCall{ID: "c"})}, false},
		"result without id":    {[]ai.Message{user(ai.ToolResult{})}, false},
		"result after text":    {[]ai.Message{user(ai.Text{Text: "x"}, ai.ToolResult{CallID: "c"})}, true},
		"pointer text":         {[]ai.Message{user(&ai.Text{Text: "x"})}, false},
		"pointer image":        {[]ai.Message{user(&ai.Image{})}, false},
		"pointer call":         {[]ai.Message{assistant(&ai.ToolCall{ID: "c", Name: "n"})}, false},
		"pointer result":       {[]ai.Message{user(&ai.ToolResult{CallID: "c"})}, false},
		"nil part":             {[]ai.Message{user(nil)}, false},
		"nested call":          {[]ai.Message{user(ai.ToolResult{CallID: "c", Parts: []ai.Part{ai.ToolCall{ID: "c", Name: "n"}}})}, false},
		"nested result":        {[]ai.Message{user(ai.ToolResult{CallID: "c", Parts: []ai.Part{ai.ToolResult{CallID: "d"}}})}, false},
		"nested pointer":       {[]ai.Message{user(ai.ToolResult{CallID: "c", Parts: []ai.Part{&ai.Text{}}})}, false},
		"nested nil":           {[]ai.Message{user(ai.ToolResult{CallID: "c", Parts: []ai.Part{nil}})}, false},
		"second message error": {[]ai.Message{user(ai.Text{Text: "ok"}), assistant(ai.ToolResult{CallID: "c"})}, false},
	} {
		t.Run(name, func(t *testing.T) {
			err := Messages(tc.msgs, tc.first)
			require.ErrorIs(t, err, ErrInvalid)
			assert.NotContains(t, err.Error(), "ok")
		})
	}
	// Order is only enforced when asked for.
	require.NoError(t, Messages([]ai.Message{user(ai.Text{Text: "x"}, ai.ToolResult{CallID: "c"})}, false))
}

func TestMessagesErrorsHoldNoContent(t *testing.T) {
	err := Messages([]ai.Message{user(&ai.Text{Text: "sentinel-secret"})}, false)
	require.Error(t, err)
	assert.NotContains(t, err.Error(), "sentinel-secret")
}
