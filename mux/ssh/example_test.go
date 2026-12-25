package ssh_test

import (
	"context"
	"log"
	"time"

	"bnema.dev/libnefer/mux/ssh"
)

// The local side runs "app serve-stdio" on the host and talks to it.
func ExampleDial() {
	cmd := ssh.RemoteCommand("user@host", ssh.CommandOptions{ConnectTimeout: 10 * time.Second}, "app", "serve-stdio")
	conn, err := ssh.Dial(context.Background(), cmd, ssh.Options{})
	if err != nil {
		log.Print(err)
		return
	}
	defer conn.Close()

	if err := conn.Send([]byte("hello")); err != nil {
		log.Print(err)
		return
	}
	reply, err := conn.Recv()
	if err != nil {
		log.Print(err)
		return
	}
	log.Printf("%s", reply)
}

// The remote side, "app serve-stdio", answers on its standard input and output.
// It must write nothing else to standard output.
func ExampleStdio() {
	conn := ssh.Stdio()
	defer conn.Close()

	message, err := conn.Recv()
	if err != nil {
		log.Print(err)
		return
	}
	if err := conn.Send(message); err != nil {
		log.Print(err)
	}
}
