// Package control is a client for the NeferWL control socket.
//
// It holds the wire types, errors and wait levels, the Transport and Dialer
// ports, and the Client built on them. A Subscription follows the session's
// state stream through the Stream and StreamDialer ports: Next returns one
// event at a time, reconnects with bounded backoff after a loss, and never
// re-sends anything but subscribe. It never imports net: concrete
// transports live in adapter packages such as control/unixsock.
package control
