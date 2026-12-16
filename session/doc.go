//go:build unix

// Package session starts and removes isolated NeferWL sessions through the
// neferwl CLI. It creates a private temporary root in /tmp and redirects HOME,
// XDG_RUNTIME_DIR, XDG_STATE_HOME, XDG_CONFIG_HOME, XDG_CACHE_HOME and
// XDG_DATA_HOME into it. The CLI inherits the rest of the environment except
// WAYLAND_* and NEFERWL_* variables, DISPLAY, and DBUS_SESSION_BUS_ADDRESS.
// Unless Options.Bin is set, the helper selects the binary using NEFERWL_BIN
// or, if unset or empty, PATH. This is not a security sandbox.
package session
