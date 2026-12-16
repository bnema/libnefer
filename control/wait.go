package control

import (
	"fmt"
	"strconv"
	"strings"
	"time"
)

// WaitLevel is how far a request must progress before the reply.
type WaitLevel string

// Wait levels, in increasing order.
const (
	Committed WaitLevel = "committed"
	Settled   WaitLevel = "settled"
	Presented WaitLevel = "presented"
)

// Valid reports whether l is a known level.
func (l WaitLevel) Valid() bool {
	return l == Committed || l == Settled || l == Presented
}

// MaxTimeout is the largest request timeout the server accepts.
const MaxTimeout = 5 * time.Minute

// ValidateTimeout rejects negative timeouts and those above MaxTimeout.
func ValidateTimeout(d time.Duration) error {
	if d < 0 {
		return fmt.Errorf("%w: negative timeout", ErrInvalidArgument)
	}
	if d > MaxTimeout {
		return fmt.Errorf("%w: timeout exceeds %s", ErrInvalidArgument, MaxTimeout)
	}
	return nil
}

// Until is a predicate that must hold, on top of the wait level, before the
// reply. Its value is the wire form.
type Until string

// WindowMappedApp holds when a window with the app ID mapped after the request.
func WindowMappedApp(appID string) Until { return Until("window-mapped app_id=" + appID) }

// WindowMappedMark holds when a window with the mark mapped after the request.
func WindowMappedMark(mark string) Until { return Until("window-mapped mark=" + mark) }

// FocusedApp holds when a window with the app ID has focus.
func FocusedApp(appID string) Until { return Until("focused app_id=" + appID) }

// FocusedMark holds when a window with the mark has focus.
func FocusedMark(mark string) Until { return Until("focused mark=" + mark) }

// Unmapped holds when the window is gone.
func Unmapped(id uint64) Until { return Until("unmapped id=" + strconv.FormatUint(id, 10)) }

func (u Until) String() string { return string(u) }

// Validate rejects empty values and values containing whitespace or control
// characters, which would corrupt the predicate grammar.
func (u Until) Validate() error {
	head, val, ok := strings.Cut(string(u), "=")
	if !ok || val == "" {
		return fmt.Errorf("%w: until %q has no value", ErrInvalidArgument, string(u))
	}
	if strings.HasSuffix(head, " mark") && !ValidMarkName(val) {
		return fmt.Errorf("%w: invalid mark name %q", ErrInvalidArgument, val)
	}
	for _, r := range val {
		if r <= ' ' || r == 0x7f {
			return fmt.Errorf("%w: until value has whitespace or control characters", ErrInvalidArgument)
		}
	}
	return nil
}

// ValidMarkName reports whether s is 1 to 64 bytes of [A-Za-z0-9_-].
func ValidMarkName(s string) bool {
	if s == "" || len(s) > 64 {
		return false
	}
	for i := 0; i < len(s); i++ {
		b := s[i]
		if (b < 'a' || b > 'z') && (b < 'A' || b > 'Z') && (b < '0' || b > '9') && b != '_' && b != '-' {
			return false
		}
	}
	return true
}
