package control

import (
	"fmt"
	"strconv"
	"strings"
	"time"
	"unicode"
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

// WindowMappedMark holds once a window holds the mark that did not hold it
// before the request. A window that gains the mark counts, as does a newly
// mapped one; a window that already held it does not.
func WindowMappedMark(mark string) Until { return Until("window-mapped mark=" + mark) }

// FocusedApp holds when a window with the app ID has focus.
func FocusedApp(appID string) Until { return Until("focused app_id=" + appID) }

// FocusedMark holds when a window with the mark has focus.
func FocusedMark(mark string) Until { return Until("focused mark=" + mark) }

// Unmapped holds when the window is gone.
func Unmapped(id uint64) Until { return Until("unmapped id=" + strconv.FormatUint(id, 10)) }

func (u Until) String() string { return string(u) }

// Validate checks u against the server grammar: "window-mapped" or "focused"
// with app_id=<id> or mark=<name>, or "unmapped" with id=<nonzero number>.
// Whitespace (Unicode included) and control characters are never allowed in
// a selector value.
func (u Until) Validate() error {
	fields := strings.Fields(string(u))
	if len(fields) != 2 || string(u) != fields[0]+" "+fields[1] {
		return fmt.Errorf("%w: until %q must be '<predicate> <selector>=<value>'", ErrInvalidArgument, string(u))
	}
	key, val, ok := strings.Cut(fields[1], "=")
	if !ok || val == "" {
		return fmt.Errorf("%w: until selector %q has no value", ErrInvalidArgument, fields[1])
	}
	for _, r := range val {
		if unicode.IsSpace(r) || unicode.IsControl(r) {
			return fmt.Errorf("%w: until value has whitespace or control characters", ErrInvalidArgument)
		}
	}
	switch fields[0] {
	case "window-mapped", "focused":
		switch key {
		case "app_id":
			return nil
		case "mark":
			if ValidMarkName(val) {
				return nil
			}
			return fmt.Errorf("%w: invalid mark name %q", ErrInvalidArgument, val)
		}
	case "unmapped":
		if id, err := strconv.ParseUint(val, 10, 64); key == "id" && err == nil && id != 0 {
			return nil
		}
	}
	return fmt.Errorf("%w: unknown until predicate %q", ErrInvalidArgument, string(u))
}

// ValidMarkName says whether s can name a window mark: it must be between one
// and 64 bytes long and use only ASCII letters, digits, underscores and
// hyphens.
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
