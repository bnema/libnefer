// Package pty runs programs attached to a pseudo-terminal on Linux and macOS.
//
// Input goes either through Write, which blocks while the program does not read,
// or through Send and Reply, which queue it and never block: use these from a
// loop that must not wait, such as that of a user interface.
//
// By default Read ends when every process has left the terminal, and Close hangs
// up the program, then kills it. Options.ReadEndsAtExit and Options.PatientClose
// suit a terminal window: it closes when its program exits, and a shell it
// closes can still save its history.
//
// Concurrency: the methods of a PTY are safe for concurrent use.
package pty
