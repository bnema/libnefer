//go:build unix

// Package session starts and removes isolated NeferWL sessions through the
// neferwl CLI, under a private /tmp root with an environment that never reaches
// the user's desktop.
package session
