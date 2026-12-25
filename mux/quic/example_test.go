package quic_test

import (
	"context"
	"fmt"
	"log"
	"time"

	"bnema.dev/libnefer/mux/quic"
)

// The server behind sshquic.Bootstrap: it prints its credentials, then nothing
// else on standard output.
func ExampleNewServer() {
	server, readiness, err := quic.NewServer(quic.Config{Protocol: "app/1", ServerName: "app"})
	if err != nil {
		log.Print(err)
		return
	}
	defer server.Close()
	line, err := quic.EncodeReadiness(readiness)
	if err != nil {
		log.Print(err)
		return
	}
	fmt.Printf("%s\n", line)

	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	conn, err := server.Accept(ctx) // stops listening once the client is connected
	if err != nil {
		log.Print(err)
		return
	}
	defer func() {
		conn.Close()
		// The last messages are still being sent: wait before the process exits.
		closeCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		conn.WaitClosed(closeCtx)
	}()

	if err := conn.Send([]byte("hello")); err != nil {
		log.Print(err)
	}
}
