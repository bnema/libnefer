//go:build unix

package sshquic_test

import (
	"context"
	"log"
	"os"
	"time"

	"bnema.dev/libnefer/mux/quic"
	"bnema.dev/libnefer/mux/ssh"
	"bnema.dev/libnefer/mux/sshquic"
)

// The local side runs "app serve-start" on the host, then connects to the
// server it started. The first Recv reports a refusal (quic.ErrRefused).
func ExampleDial() {
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	conn, err := sshquic.Dial(ctx, sshquic.Options{
		Command: ssh.RemoteCommand("user@host", ssh.CommandOptions{}, "app", "serve-start"),
		Host:    "user@host",
		QUIC:    quic.Config{Protocol: "app/1", ServerName: "app"},
	})
	if err != nil {
		log.Print(err)
		return
	}
	defer conn.Close()

	message, err := conn.Recv()
	if err != nil {
		log.Print(err)
		return
	}
	log.Printf("%s", message)
}

// The remote side, "app serve-start", leaves "app serve" running in the
// background. See the quic.NewServer example for "app serve".
func ExampleBootstrap() {
	executable, err := os.Executable()
	if err != nil {
		log.Print(err)
		return
	}
	err = sshquic.Bootstrap(context.Background(), sshquic.Helper{
		Path:          executable,
		Args:          []string{"serve"},
		SSHConnection: os.Getenv("SSH_CONNECTION"),
	}, os.Stdout)
	if err != nil {
		log.Print(err)
	}
}
