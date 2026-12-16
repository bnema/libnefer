//go:build unix

// Package headless starts isolated NeferWL sessions for tests and examples.
//
// Sessions are created and removed with the neferwl CLI only, under a short
// temporary root, with an environment that never touches the user's desktop.
package headless
