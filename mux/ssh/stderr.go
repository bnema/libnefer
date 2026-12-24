package ssh

import (
	"bytes"
	"strings"
	"sync"
	"unicode"
	"unicode/utf8"
)

const (
	// defaultStderrLimit is the number of bytes a Stderr keeps by default.
	defaultStderrLimit = 4 << 10
	// diagnosticLimit bounds the text that String returns.
	diagnosticLimit = 512
)

// Stderr keeps the start of what a child process writes to standard error. It
// is safe for concurrent use, so it can be read while the child still runs.
type Stderr struct {
	mu       sync.Mutex
	buf      bytes.Buffer
	limit    int
	overflow bool // some output was dropped
}

// NewStderr returns a Stderr that keeps at most limit bytes. A limit of zero or
// less means 4 KiB.
func NewStderr(limit int) *Stderr {
	if limit <= 0 {
		limit = defaultStderrLimit
	}
	return &Stderr{limit: limit}
}

// Write keeps what fits under the limit and drops the rest. It always reports
// the whole of p as written, so the child is never blocked.
func (s *Stderr) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	// The buffer never exceeds the limit, so the room is never negative.
	kept := min(len(p), s.limit-s.buf.Len())
	s.overflow = s.overflow || kept < len(p)
	_, _ = s.buf.Write(p[:kept])
	return len(p), nil
}

// String returns at most 512 bytes of the captured text, without terminal
// escapes, control characters or surrounding space. Newlines and tabs stay.
func (s *Stderr) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return sanitize(s.buf.String())
}

// sanitize strips terminal escapes and control bytes and truncates the result
// to diagnosticLimit.
func sanitize(raw string) string {
	var b strings.Builder
	b.Grow(min(len(raw), diagnosticLimit))
	for i := 0; i < len(raw); {
		if raw[i] == 0x1b {
			i = skipEscape(raw, i+1)
			continue
		}
		r, size := utf8.DecodeRuneInString(raw[i:])
		if r == utf8.RuneError && size == 1 {
			i++
			continue
		}
		if unicode.IsPrint(r) || r == '\t' || r == '\n' {
			if b.Len()+size > diagnosticLimit {
				break
			}
			b.WriteRune(r)
		}
		i += size
	}
	return strings.TrimSpace(b.String())
}

// skipEscape returns the index just past the terminal escape sequence whose
// byte after ESC is at i.
func skipEscape(s string, i int) int {
	if i >= len(s) {
		return i
	}
	switch s[i] {
	case '[': // CSI: ESC [ ... final byte in 0x40-0x7E
		i++
		for i < len(s) {
			ch := s[i]
			i++
			if ch >= 0x40 && ch <= 0x7e {
				break
			}
		}
		return i
	case ']': // OSC: ESC ] ... BEL or ST (ESC \)
		i++
		for i < len(s) {
			if s[i] == 0x07 {
				return i + 1
			}
			if s[i] == 0x1b && i+1 < len(s) && s[i+1] == '\\' {
				return i + 2
			}
			i++
		}
		return i
	default: // two-byte or unknown escape: drop ESC and the next byte
		return i + 1
	}
}
