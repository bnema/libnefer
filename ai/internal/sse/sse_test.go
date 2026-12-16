package sse

import (
	"context"
	"fmt"
	"io"
	"strings"
	"testing"
	"testing/synctest"

	"bnema.dev/libnefer/ai"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func readAll(t *testing.T, in string, limit int) ([]Event, error) {
	t.Helper()
	var evs []Event
	err := ReadLimit(strings.NewReader(in), limit, func(ev Event) bool {
		evs = append(evs, ev)
		return true
	})
	return evs, err
}

func TestReadFraming(t *testing.T) {
	for name, tc := range map[string]struct {
		in   string
		want []Event
	}{
		"lf":             {"event: a\ndata: 1\n\n", []Event{{"a", "1"}}},
		"crlf":           {"event: a\r\ndata: 1\r\n\r\n", []Event{{"a", "1"}}},
		"comments":       {": keepalive\ndata: 1\n: x\n\n", []Event{{"", "1"}}},
		"multiline data": {"data: a\ndata: b\ndata:\ndata: c\n\n", []Event{{"", "a\nb\n\nc"}}},
		"empty data":     {"data:\n\n", []Event{{"", ""}}},
		"no space":       {"data:x\n\n", []Event{{"", "x"}}},
		"no colon":       {"data\n\n", []Event{{"", ""}}},
		"name only":      {"event: a\n\n", nil},
		"blank lines":    {"\n\n\ndata: 1\n\n", []Event{{"", "1"}}},
		"two events":     {"data: 1\n\ndata: 2\n\n", []Event{{"", "1"}, {"", "2"}}},
		"name resets":    {"event: a\ndata: 1\n\ndata: 2\n\n", []Event{{"a", "1"}, {"", "2"}}},
		"ignored fields": {"id: 7\nretry: 5\ndata: 1\n\n", []Event{{"", "1"}}},
		"unterminated":   {"data: 1\n\ndata: 2", []Event{{"", "1"}}},
		"no final blank": {"data: 1\n\ndata: 2\n", []Event{{"", "1"}}},
	} {
		t.Run(name, func(t *testing.T) {
			got, err := readAll(t, tc.in, MaxEventSize)
			require.NoError(t, err)
			assert.Equal(t, tc.want, got)
		})
	}
}

func TestReadLongLine(t *testing.T) {
	big := strings.Repeat("x", 200<<10)
	got, err := readAll(t, "data: "+big+"\n\n", MaxEventSize)
	require.NoError(t, err)
	require.Len(t, got, 1)
	assert.Equal(t, big, got[0].Data)
}

func TestReadEventCap(t *testing.T) {
	_, err := readAll(t, "data: "+strings.Repeat("x", 100)+"\n\n", 64)
	assert.ErrorIs(t, err, ErrEventTooLarge)
	// Many small lines add up to one event.
	_, err = readAll(t, strings.Repeat("data: xxxxxxxx\n", 20)+"\n", 64)
	assert.ErrorIs(t, err, ErrEventTooLarge)
	// The cap is per event.
	got, err := readAll(t, strings.Repeat("data: xxxxxxxx\n\n", 20), 64)
	require.NoError(t, err)
	assert.Len(t, got, 20)
}

func TestReadStop(t *testing.T) {
	n := 0
	err := Read(strings.NewReader("data: 1\n\ndata: 2\n\n"), func(Event) bool { n++; return false })
	require.NoError(t, err)
	assert.Equal(t, 1, n)
}

// deltas is a handler sending one TextDelta per event; the data "end" is the
// terminal event.
func deltas(ctx context.Context, usage *ai.Usage) Handler {
	return Handler{
		Event: func(ev Event, send func(ai.Event) bool) (bool, error) {
			switch ev.Data {
			case "end":
				return true, nil
			case "boom":
				return false, fmt.Errorf("boom")
			}
			if !send(ai.TextDelta{Text: ev.Data}) {
				return false, ctx.Err()
			}
			return false, nil
		},
		Usage: func() *ai.Usage { return usage },
	}
}

func drain(out <-chan ai.Event) []ai.Event {
	var evs []ai.Event
	for ev := range out {
		evs = append(evs, ev)
	}
	return evs
}

func countDone(evs []ai.Event) (n int) {
	for _, ev := range evs {
		if _, ok := ev.(ai.Done); ok {
			n++
		}
	}
	return n
}

func TestRunCancelWithFullBuffer(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		pr, pw := io.Pipe()
		out := Run(ctx, "t", pr, deltas(ctx, nil))

		werr := make(chan error, 1)
		go func() {
			for i := 0; ; i++ {
				if _, err := fmt.Fprintf(pw, "data: %d\n\n", i); err != nil {
					werr <- err
					return
				}
			}
		}()
		// The consumer never reads: the buffer fills and the producer blocks.
		synctest.Wait()
		assert.Len(t, out, buffer)

		cancel()
		synctest.Wait()
		// The body was closed, which released the blocked writer.
		assert.ErrorIs(t, <-werr, io.ErrClosedPipe)

		evs := drain(out)
		require.NotEmpty(t, evs)
		assert.Equal(t, 1, countDone(evs))
		assert.Equal(t, ai.Done{Err: context.Canceled}, evs[len(evs)-1])
	})
}

func TestRunSuccessKeepsEveryEvent(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		pr, pw := io.Pipe()
		out := Run(context.Background(), "t", pr, deltas(context.Background(), &ai.Usage{InputTokens: 3, OutputTokens: 4}))
		const n = 3*buffer + 5
		go func() {
			defer pw.Close()
			for i := 0; i < n; i++ {
				fmt.Fprintf(pw, "data: %d\n\n", i)
			}
			fmt.Fprint(pw, "data: end\n\n")
		}()
		// The producer blocks on a full buffer; nothing may be dropped.
		synctest.Wait()

		evs := drain(out)
		var want []ai.Event
		for i := 0; i < n; i++ {
			want = append(want, ai.TextDelta{Text: fmt.Sprint(i)})
		}
		want = append(want, ai.Usage{InputTokens: 3, OutputTokens: 4}, ai.Done{})
		assert.Equal(t, want, evs)
	})
}

func TestRunCancelWhileSendingFinalEvents(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		pr, pw := io.Pipe()
		out := Run(ctx, "t", pr, deltas(ctx, &ai.Usage{InputTokens: 1}))
		go func() {
			defer pw.Close()
			for i := 0; i < buffer; i++ {
				fmt.Fprintf(pw, "data: %d\n\n", i)
			}
			fmt.Fprint(pw, "data: end\n\n")
		}()
		// Buffer is full of deltas and the producer is blocked sending Usage.
		synctest.Wait()
		cancel()
		synctest.Wait()

		evs := drain(out)
		assert.Equal(t, 1, countDone(evs))
		assert.Equal(t, ai.Done{Err: context.Canceled}, evs[len(evs)-1])
		for _, ev := range evs {
			assert.NotEqual(t, ai.Usage{InputTokens: 1}, ev, "usage must not follow a cancel")
		}
	})
}

func TestRunErrors(t *testing.T) {
	for name, tc := range map[string]struct {
		in      string
		wantErr string
		is      error
	}{
		"truncated mid event": {"data: 1\n\ndata: 2\n", "t: stream ended early", io.ErrUnexpectedEOF},
		"no terminal":         {"data: 1\n\n", "t: stream ended early", io.ErrUnexpectedEOF},
		"handler error":       {"data: boom\n\n", "t: boom", nil},
		"oversized":           {"data: " + strings.Repeat("x", MaxEventSize) + "\n\n", "t: read stream", ErrEventTooLarge},
	} {
		t.Run(name, func(t *testing.T) {
			out := Run(context.Background(), "t", io.NopCloser(strings.NewReader(tc.in)), deltas(context.Background(), &ai.Usage{}))
			evs := drain(out)
			done, ok := evs[len(evs)-1].(ai.Done)
			require.True(t, ok)
			require.Error(t, done.Err)
			assert.Contains(t, done.Err.Error(), tc.wantErr)
			if tc.is != nil {
				assert.ErrorIs(t, done.Err, tc.is)
			}
			for _, ev := range evs {
				assert.NotEqual(t, ai.Usage{}, ev, "no usage on failure")
			}
		})
	}
}

func TestRunWithoutUsage(t *testing.T) {
	out := Run(context.Background(), "t", io.NopCloser(strings.NewReader("data: a\n\ndata: end\n\n")), deltas(context.Background(), nil))
	assert.Equal(t, []ai.Event{ai.TextDelta{Text: "a"}, ai.Done{}}, drain(out))
}
