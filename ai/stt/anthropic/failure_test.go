package anthropic

import (
	"bytes"
	"context"
	"errors"
	"testing"
	"testing/synctest"
	"time"

	"github.com/coder/websocket"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"

	"bnema.dev/libnefer/ai"
)

func TestAudioWriteFailure(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		writeErr := errors.New("audio write failed")
		c := newConn(t)
		readsBlock(c)
		c.EXPECT().Write(mock.Anything, websocket.MessageText, []byte(keepAliveMsg)).Return(nil)
		c.EXPECT().Write(mock.Anything, websocket.MessageBinary, mock.Anything).Return(writeErr).Once()
		_, err := (&Transcriber{}).run(context.Background(), c, bytes.NewReader(make([]byte, ai.BytesPerSecond)), nil, 0)
		assert.ErrorIs(t, err, writeErr)
	})
}

// The final deadline is reported even when the reader is slow to stop.
func TestFinalDeadlineWithSlowReader(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c := newConn(t)
		c.EXPECT().Read(mock.Anything).RunAndReturn(func(ctx context.Context) (websocket.MessageType, []byte, error) {
			<-ctx.Done()
			time.Sleep(time.Second) // virtual time: the deadline is seen first
			return 0, nil, ctx.Err()
		})
		c.EXPECT().Write(mock.Anything, mock.Anything, mock.Anything).Return(nil)
		_, err := (&Transcriber{}).run(context.Background(), c, bytes.NewReader(nil), nil, 0)
		assert.ErrorContains(t, err, "timed out")
	})
}
