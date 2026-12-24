// Package owner lets the subpackages of wayland run work on a connection's
// owner goroutine without adding to the public API.
package owner

// Post queues task for the next Dispatch of conn, a *wayland.Conn, which runs
// it on the owner goroutine. It is safe from any goroutine and never blocks.
// Once the connection is closed the task is dropped. Package wayland sets it.
var Post func(conn any, task func())
