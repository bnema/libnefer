package control

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"
)

// An ended context wins even when the turn is free. The select picks at random,
// so repeat until both of its branches have surely run.
func TestAcquireWithEndedContext(t *testing.T) {
	c := &Client{sem: make(chan struct{}, 1), done: make(chan struct{})}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	for range 64 {
		require.ErrorIs(t, c.acquire(ctx), context.Canceled)
		require.Empty(t, c.sem, "the turn is given back")
	}
}
