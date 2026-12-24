package ssh

import "strings"

// Failure is why ssh could not reach a host, as far as its messages tell.
type Failure uint8

const (
	// FailureNone means no known cause.
	FailureNone Failure = iota
	// FailureTrust means the host key was refused.
	FailureTrust
	// FailureAuthentication means the user could not authenticate.
	FailureAuthentication
	// FailureTimeout means the connection timed out.
	FailureTimeout
)

// String returns the name of the failure in lower case.
func (f Failure) String() string {
	switch f {
	case FailureNone:
		return "none"
	case FailureTrust:
		return "trust"
	case FailureAuthentication:
		return "authentication"
	case FailureTimeout:
		return "timeout"
	default:
		return "unknown"
	}
}

// Classify reads the standard error of ssh and returns the cause of the
// failure, so that a program can report it without showing remote text.
func Classify(stderr string) Failure {
	text := strings.ToLower(stderr)
	switch {
	case strings.Contains(text, "host key verification failed"),
		strings.Contains(text, "remote host identification has changed"):
		return FailureTrust
	case strings.Contains(text, "permission denied ("),
		strings.Contains(text, "unable to authenticate"),
		strings.Contains(text, "authentication required"),
		strings.Contains(text, "too many authentication failures"):
		return FailureAuthentication
	case strings.Contains(text, "timed out"):
		return FailureTimeout
	default:
		return FailureNone
	}
}
