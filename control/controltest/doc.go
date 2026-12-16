// Package controltest provides Server, an in-process stand-in for a NeferWL
// control socket, for testing code that talks to the control protocol.
//
// The server listens on a real unix socket at
// <RuntimeDir()>/neferwl/sessions/<id>/control.sock, so it works with
// unixsock.Dial and control.WithRuntimeDir. Replies are scripted per
// operation, replayed from recorded wire files, or deliberately broken.
package controltest
