// Package control is a client for the NeferWL control socket.
//
// It holds the wire types, errors and wait levels, the Transport and Dialer
// ports, and the Client built on them. It never imports net: concrete
// transports live in adapter packages such as control/unixsock.
package control
