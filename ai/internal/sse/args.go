package sse

import (
	"bytes"
	"encoding/json"
	"errors"
	"regexp"
)

// MaxToolArgs caps the accumulated arguments of one tool call.
const MaxToolArgs = 4 << 20

// Protocol errors. They never carry provider-supplied text.
var (
	ErrProtocol     = errors.New("protocol error")
	ErrToolArgs     = errors.New("malformed tool arguments")
	ErrToolArgsSize = errors.New("tool arguments too large")
)

// ToolArgs validates assembled tool-call arguments: empty (or blank) means no
// arguments and becomes {}; anything else must be one JSON object.
func ToolArgs(s string) (json.RawMessage, error) {
	b := bytes.TrimSpace([]byte(s))
	if len(b) == 0 {
		return json.RawMessage("{}"), nil
	}
	if b[0] != '{' || !json.Valid(b) {
		return nil, ErrToolArgs
	}
	return json.RawMessage(b), nil
}

var safeCode = regexp.MustCompile(`^[a-z0-9_.-]{1,64}$`)

// SafeCode returns a provider error code or type only when it is a plain
// identifier, otherwise "". Provider text outside that shape may carry
// anything, secrets included, so it is never passed on.
func SafeCode(s string) string {
	if safeCode.MatchString(s) {
		return s
	}
	return ""
}
