package control

import "errors"

// Error is a failure reported by the server in a reply.
type Error struct {
	Code   string
	Detail string
}

func (e *Error) Error() string {
	if e == nil {
		return "neferwl: <nil error>"
	}
	if e.Detail == "" {
		return "neferwl: " + e.Code
	}
	return "neferwl: " + e.Code + ": " + e.Detail
}

// Is reports whether target is an *Error with the same code, so the
// sentinels below match any server error carrying that code.
func (e *Error) Is(target error) bool {
	t, ok := target.(*Error)
	return ok && e != nil && t != nil && t.Code == e.Code
}

// Server error codes, matched with errors.Is.
var (
	ErrBadRequest     error = &Error{Code: "bad-request"}
	ErrUnknownCommand error = &Error{Code: "unknown-command"}
	ErrForbidden      error = &Error{Code: "forbidden"}
	ErrLocked         error = &Error{Code: "locked"}
	ErrBusy           error = &Error{Code: "busy"}
	ErrTimeout        error = &Error{Code: "timeout"}
	ErrCaptureFailed  error = &Error{Code: "capture-failed"}
	ErrNoTarget       error = &Error{Code: "no-target"}
)

// Client-side errors.
var (
	// ErrSessionNotFound means no control socket exists for the session.
	ErrSessionNotFound = errors.New("neferwl: session not found")
	// ErrIncompatibleVersion means the server does not speak protocol v1.
	ErrIncompatibleVersion = errors.New("neferwl: incompatible protocol version")
	// ErrNotAllowed means the client refuses to send the request.
	ErrNotAllowed = errors.New("neferwl: action not allowed")
	// ErrProtocol means the server's reply was malformed or mismatched.
	ErrProtocol = errors.New("neferwl: protocol error")
	// ErrClosed means the client is closed or unusable after an earlier error.
	ErrClosed = errors.New("neferwl: client closed")
	// ErrInvalidArgument means a request failed client-side validation.
	ErrInvalidArgument = errors.New("neferwl: invalid argument")

	// ErrStale means the observed state can no longer be trusted.
	ErrStale = errors.New("neferwl: state is stale")

	// ErrReconnect means a subscription gave up reconnecting.
	ErrReconnect = errors.New("neferwl: reconnection failed")
)

// Err returns nil for a successful reply, otherwise the *Error it carries.
func (r Reply) Err() error {
	if r.OK {
		return nil
	}
	code := r.ErrorCode
	if code == "" {
		code = "unknown"
	}
	return &Error{Code: code, Detail: r.Detail}
}
