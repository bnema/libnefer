//go:build linux

package pty

import (
	"io"
	"testing"

	"github.com/stretchr/testify/require"
)

// real I/O: a key goes to a program that sends it back.
func TestSendAndReadAllocNothing(t *testing.T) {
	for name, o := range map[string]Options{"default": {}, "terminal": terminal} {
		t.Run(name, func(t *testing.T) {
			p := startTerminal(t, o, `stty raw -echo; echo ready; exec cat`)
			awaitOutput(t, p, "ready\n")
			key, b := []byte("k"), make([]byte, 16)
			roundTrip := func() {
				p.Send(key)
				if _, err := io.ReadFull(p, b[:1]); err != nil {
					t.Error(err)
				}
			}
			roundTrip()
			roundTrip() // both buffers of the queue
			require.Zero(t, testing.AllocsPerRun(100, roundTrip))
		})
	}
}

// real I/O: what a program wrote before it exited.
func TestReadAfterTheExitAllocNothing(t *testing.T) {
	p := startTerminal(t, terminal, `printf '%01000d' 0`)
	wait(t, p.exited, "the exit")
	b := make([]byte, 1)
	require.Zero(t, testing.AllocsPerRun(100, func() {
		if _, err := p.Read(b); err != nil {
			t.Error(err)
		}
	}))
}
