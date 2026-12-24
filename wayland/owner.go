package wayland

import "bnema.dev/libnefer/wayland/internal/owner"

func init() {
	owner.Post = func(conn any, task func()) { conn.(*Conn).q.postTask(task) }
}
