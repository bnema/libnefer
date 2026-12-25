// Package capture lists foreign toplevels and captures individual toplevels
// (without overlays) or whole outputs into caller-owned shm frames.
//
// Authorization is the compositor's job: the package holds no allowlist or
// session policy and reports a refusal as [ErrDenied]. NeferWL requires the
// capture capability to capture and windows to list. Like the rest of
// wayland, every call runs on the owner goroutine and the package returns
// errors without logging.
package capture
