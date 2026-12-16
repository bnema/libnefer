package unixsock_test

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"bnema.dev/libnefer/control"
	"bnema.dev/libnefer/control/controltest"
)

type pair struct{ req, rep []byte }

func readPairs(t *testing.T, path string) []pair {
	t.Helper()
	f, err := os.Open(path)
	require.NoError(t, err)
	defer f.Close()
	sc := bufio.NewScanner(f)
	sc.Buffer(nil, 1<<24)
	var lines [][]byte
	for sc.Scan() {
		if l := bytes.TrimSpace(sc.Bytes()); len(l) > 0 {
			lines = append(lines, bytes.Clone(l))
		}
	}
	require.NoError(t, sc.Err())
	require.Zero(t, len(lines)%2, path)
	var out []pair
	for i := 0; i < len(lines); i += 2 {
		out = append(out, pair{lines[i], lines[i+1]})
	}
	return out
}

func decodeMap(t *testing.T, b []byte) map[string]any {
	t.Helper()
	var m map[string]any
	require.NoError(t, json.Unmarshal(b, &m))
	return m
}

func withoutID(m map[string]any) map[string]any {
	delete(m, "id")
	return m
}

// recorded returns the single recorded request line of a wire file.
func recorded(t *testing.T, file string, i int) []byte {
	t.Helper()
	return readPairs(t, filepath.Join("..", "testdata", "wire", file))[i].req
}

// TestGoldenRequests drives the client through the recorded scenarios and
// compares each request it puts on the wire with the recorded line, ignoring
// id. bad_request.jsonl is not covered: it records an invalid request the
// client refuses to build.
func TestGoldenRequests(t *testing.T) {
	s := controltest.NewServer(t, "demo")
	s.Replay(wireFiles(t)...)
	c := dial(t, s, "demo")
	ctx := context.Background()

	type step struct {
		file string
		i    int
		call func() error
	}
	steps := []step{
		{"state.jsonl", 0, func() error { _, err := c.State(ctx); return err }},
		{"do_settled.jsonl", 0, func() error {
			_, err := c.Do(ctx, "focus-workspace 2", control.Wait(control.Settled))
			return err
		}},
		{"do_timeout.jsonl", 0, func() error {
			_, err := c.Do(ctx, "focus-workspace 1", control.WithUntil(control.FocusedApp("nonexistent")), control.Timeout(300*time.Millisecond))
			return err
		}},
		{"do_unknown.jsonl", 0, func() error { _, err := c.Do(ctx, "no-such-action"); return err }},
		{"inject.jsonl", 0, func() error { _, err := c.Type(ctx, "x"); return err }},
		{"inject.jsonl", 1, func() error { _, err := c.PointerMove(ctx, 10, 20); return err }},
		{"shot.jsonl", 0, func() error { _, err := c.Shot(ctx, nil, true, 0); return err }},
		{"do_piggyback_shot.jsonl", 0, func() error {
			_, err := c.Do(ctx, "focus-workspace 1", control.Wait(control.Presented), control.WithShot("HEADLESS-1"))
			return err
		}},
	}
	var want []map[string]any
	for _, st := range steps {
		_ = st.call() // failure replies are expected for some steps
		want = append(want, withoutID(decodeMap(t, recorded(t, st.file, st.i))))
	}
	raw := s.RawRequests()
	require.Len(t, raw, len(steps)+1) // hello first
	assert.Equal(t, withoutID(decodeMap(t, recorded(t, "hello.jsonl", 0))), withoutID(decodeMap(t, raw[0])), "hello")
	for i, st := range steps {
		assert.Equal(t, want[i], withoutID(decodeMap(t, raw[i+1])), "%s #%d", st.file, st.i)
	}
}

// TestGoldenRepliesLoseNothing decodes every recorded reply into the typed
// Reply and checks that re-encoding it reproduces every recorded top-level
// field with its recorded value (ids aside, since null decodes to 0).
func TestGoldenRepliesLoseNothing(t *testing.T) {
	for _, file := range wireFiles(t) {
		for i, p := range readPairs(t, file) {
			var rep control.Reply
			require.NoError(t, json.Unmarshal(p.rep, &rep), "%s #%d", file, i)
			out, err := json.Marshal(rep)
			require.NoError(t, err)
			orig, back := decodeMap(t, p.rep), decodeMap(t, out)
			delete(orig, "id")
			delete(back, "id")
			// Every recorded field must come back unchanged. Fields the
			// server omitted (e.g. state on hello) may appear zero-valued.
			for k, v := range orig {
				assert.Contains(t, back, k, "%s #%d", file, i)
				assert.Equal(t, v, back[k], "%s #%d: field %q", file, i, k)
			}

			if raw, ok := orig["state"]; ok {
				assert.NotEmpty(t, rep.State.Raw, "%s #%d: state Raw", file, i)
				assert.Equal(t, raw, decodeMap(t, rep.State.Raw), "%s #%d: state", file, i)
			}
		}
	}
}

func TestGoldenHelloLosesNothing(t *testing.T) {
	var rep control.Reply
	require.NoError(t, json.Unmarshal(recordedReply(t, "hello.jsonl"), &rep))
	h := rep.Hello()
	assert.Equal(t, 1, h.Version)
	orig := decodeMap(t, recordedReply(t, "hello.jsonl"))
	assert.Len(t, h.Commands, len(orig["commands"].([]any)))
	assert.Len(t, h.Caps, len(orig["caps"].([]any)))
	b, err := json.Marshal(h.Commands)
	require.NoError(t, err)
	var cmds []any
	require.NoError(t, json.Unmarshal(b, &cmds))
	assert.Equal(t, orig["commands"], cmds)
}

func recordedReply(t *testing.T, file string) []byte {
	t.Helper()
	return readPairs(t, filepath.Join("..", "testdata", "wire", file))[0].rep
}

// TestGoldenReplay checks that the fake server hands back each recorded reply
// to the client, field for field, with the request's id.
func TestGoldenReplay(t *testing.T) {
	s := controltest.NewServer(t, "demo")
	s.Replay(wireFiles(t)...)
	c := dial(t, s, "demo")
	ctx := context.Background()

	shots, err := c.Shot(ctx, nil, true, 0)
	require.NoError(t, err)
	var want control.Reply
	require.NoError(t, json.Unmarshal(recordedReply(t, "shot.jsonl"), &want))
	assert.Equal(t, want.Shots, shots)

	st, err := c.State(ctx)
	require.NoError(t, err)
	require.NoError(t, json.Unmarshal(recordedReply(t, "state.jsonl"), &want))
	assert.JSONEq(t, string(want.State.Raw), string(st.Raw))

	rep, err := c.Do(ctx, "focus-workspace 2", control.Wait(control.Settled))
	require.NoError(t, err)
	assert.Equal(t, int64(4), rep.ID, "id is the live request's, not the recorded one")
	require.NoError(t, json.Unmarshal(recordedReply(t, "do_settled.jsonl"), &want))
	assert.JSONEq(t, string(want.State.Raw), string(rep.State.Raw))
}
