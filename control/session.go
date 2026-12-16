package control

import (
	"fmt"
	"path/filepath"
)

// MaxSessionIDLen is the longest accepted session ID.
const MaxSessionIDLen = 32

// SessionID names a NeferWL session.
type SessionID string

// ParseSessionID validates s using NeferWL's rule: 1 to 32 characters from
// [a-z0-9-], not starting with '-'.
func ParseSessionID(s string) (SessionID, error) {
	if s == "" {
		return "", fmt.Errorf("%w: empty session id", ErrInvalidArgument)
	}
	if len(s) > MaxSessionIDLen {
		return "", fmt.Errorf("%w: session id longer than %d characters", ErrInvalidArgument, MaxSessionIDLen)
	}
	if s[0] == '-' {
		return "", fmt.Errorf("%w: session id starts with '-'", ErrInvalidArgument)
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if (c < 'a' || c > 'z') && (c < '0' || c > '9') && c != '-' {
			return "", fmt.Errorf("%w: session id has invalid character %q", ErrInvalidArgument, c)
		}
	}
	return SessionID(s), nil
}

// SocketPath returns <runtimeDir>/neferwl/sessions/<id>/control.sock.
func SocketPath(runtimeDir string, id SessionID) string {
	return filepath.Join(runtimeDir, "neferwl", "sessions", string(id), "control.sock")
}
