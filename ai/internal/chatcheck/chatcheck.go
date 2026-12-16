// Package chatcheck validates the structure of chat messages before a provider
// adapter encodes them, so malformed input is rejected instead of being
// silently dropped or reshaped.
package chatcheck

import (
	"errors"
	"fmt"

	"bnema.dev/libnefer/ai"
)

// ErrInvalid is wrapped by every structural error.
var ErrInvalid = errors.New("invalid chat message")

func invalid(format string, a ...any) error {
	return fmt.Errorf("%w: %s", ErrInvalid, fmt.Sprintf(format, a...))
}

// Messages checks msgs:
//   - parts are value types (Text, Image, ToolCall, ToolResult), never nil or
//     pointers;
//   - ToolCall only in assistant messages, with an ID and a name;
//   - ToolResult only in user messages, with a call ID, and holding only Text
//     and Image parts;
//   - Text and Image only in the roles that can carry them is a provider
//     matter and is left to the adapter;
//   - a message has at least one non-empty part: non-empty text, an image, a
//     tool call or a tool result (a result with no parts still counts);
//   - with toolResultsFirst, ToolResult parts precede every other part of
//     their message (the Claude Messages API requires it).
//
// Errors name positions and Go types only, never message content.
func Messages(msgs []ai.Message, toolResultsFirst bool) error {
	for i, m := range msgs {
		if m.Role != ai.RoleUser && m.Role != ai.RoleAssistant {
			return invalid("message %d: unknown role %q", i, string(m.Role))
		}
		other, nonEmpty := false, false
		for j, p := range m.Parts {
			switch v := p.(type) {
			case ai.Text:
				other = true
				nonEmpty = nonEmpty || v.Text != ""
			case ai.Image:
				other, nonEmpty = true, true
			case ai.ToolCall:
				if m.Role != ai.RoleAssistant {
					return invalid("message %d part %d: tool call in a %s message", i, j, m.Role)
				}
				if v.ID == "" || v.Name == "" {
					return invalid("message %d part %d: tool call needs an id and a name", i, j)
				}
				other, nonEmpty = true, true
			case ai.ToolResult:
				if m.Role != ai.RoleUser {
					return invalid("message %d part %d: tool result in a %s message", i, j, m.Role)
				}
				if v.CallID == "" {
					return invalid("message %d part %d: tool result needs a call id", i, j)
				}
				nonEmpty = true
				if toolResultsFirst && other {
					return invalid("message %d part %d: tool results must come first in a user message", i, j)
				}
				for k, np := range v.Parts {
					switch np.(type) {
					case ai.Text, ai.Image:
					default:
						return invalid("message %d part %d result part %d: unsupported %T", i, j, k, np)
					}
				}
			default:
				return invalid("message %d part %d: unsupported %T (use value parts)", i, j, p)
			}
		}
		if !nonEmpty {
			return invalid("message %d: no non-empty part", i)
		}
	}
	return nil
}
