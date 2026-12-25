package livesocket_test

import (
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"

	"bnema.dev/libnefer/mux/livesocket"
)

func Example() {
	// A short path: that of a Unix socket is limited.
	dir, err := os.MkdirTemp("/tmp", "app")
	if err != nil {
		log.Fatal(err)
	}
	defer os.RemoveAll(dir)

	sockets, err := livesocket.New(dir, "app")
	if err != nil {
		log.Fatal(err)
	}
	// At startup.
	if err := errors.Join(sockets.Prune(), sockets.WriteFishHook()); err != nil {
		log.Fatal(err)
	}

	// Each time a client attaches to a session, give its shells the address
	// rather than the client's own SSH_AUTH_SOCK.
	session := [16]byte{1}
	address, err := sockets.Link(session, livesocket.SSHAgent, "", "/run/user/1000/agent")
	if err != nil {
		log.Fatal(err) // Never hand out a value refused with ErrDeadAddress.
	}
	if err := sockets.PublishEnvironment(session, []byte("SSH_AUTH_SOCK="+address+"\n")); err != nil {
		log.Fatal(err)
	}

	// Start a fish shell with "-C command", and the published values in the
	// variable sockets.ShellEnvironmentVariable names.
	command, ok := sockets.FishHook(session)
	name, err := filepath.Rel(dir, address)
	if err != nil {
		log.Fatal(err)
	}
	fmt.Println(name)
	fmt.Println(sockets.ShellEnvironmentVariable(), command != "", ok)
	// Output:
	// live/01000000000000000000000000000000/ssh-agent
	// APP_SHELL_ENV true true
}
