package chatgpt

import (
	"context"
	"io"
	"strings"
	"testing"
	"testing/synctest"

	"github.com/stretchr/testify/assert"
)

// Cancelling while a delta waits for the reader ends the stream.
func TestRunCancelledWithFullBuffer(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		body := strings.Repeat("data: {\"type\":\"response.output_text.delta\",\"delta\":\"x\"}\n\n", 100)
		ctx, cancel := context.WithCancel(t.Context())
		events := (&Chat{}).run(ctx, io.NopCloser(strings.NewReader(body)))
		synctest.Wait() // nothing reads: a send is blocked
		cancel()
		synctest.Wait()
		n := 0
		for range events {
			n++
		}
		assert.Less(t, n, 100)
	})
}
