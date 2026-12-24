package sse

import (
	"context"
	"io"
	"strings"
	"testing"

	"bnema.dev/libnefer/ai"
	"github.com/stretchr/testify/assert"
)

// A context that is already done delivers no event to the handler.
func TestRunContextAlreadyDone(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	events := Run(ctx, "x", io.NopCloser(strings.NewReader("data: {}\n\n")), Handler{
		Event: func(Event, func(ai.Event) bool) (bool, error) {
			t.Error("event delivered")
			return false, nil
		},
	})
	assert.Equal(t, []ai.Event{ai.Done{Err: context.Canceled}}, drain(events))
}
