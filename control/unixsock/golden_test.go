package unixsock_test

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"image"
	"image/png"
	"os"
	"path/filepath"
	"reflect"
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
// id. Every step also states the outcome the recorded reply implies, so a
// request that matches by accident but is answered with a failure is caught.
// The first recording in bad_request.jsonl is not covered: it holds a request
// the client refuses to build (numeric pointer args).
func TestGoldenRequests(t *testing.T) {
	s := controltest.NewServer(t, "demo")
	s.Replay(wireFiles(t)...)
	c := dial(t, s, "demo")
	ctx := context.Background()

	type step struct {
		file    string
		i       int
		wantErr error // nil: the recorded reply is a success
		call    func() error
	}
	steps := []step{
		{"state.jsonl", 0, nil, func() error { _, err := c.State(ctx); return err }},
		{"do_settled.jsonl", 0, nil, func() error {
			_, err := c.Do(ctx, "focus-workspace 2", control.Wait(control.Settled))
			return err
		}},
		{"do_timeout.jsonl", 0, control.ErrTimeout, func() error {
			_, err := c.Do(ctx, "focus-workspace 1", control.WithUntil(control.FocusedApp("nonexistent")), control.Timeout(300*time.Millisecond))
			return err
		}},
		{"do_unknown.jsonl", 0, control.ErrUnknownCommand, func() error { _, err := c.Do(ctx, "no-such-action"); return err }},
		{"inject.jsonl", 0, nil, func() error { _, err := c.Type(ctx, "x"); return err }},
		{"inject.jsonl", 1, nil, func() error { _, err := c.PointerMove(ctx, 10, 20); return err }},
		{"shot.jsonl", 0, nil, func() error { _, err := c.Shot(ctx, nil, true, 0); return err }},
		{"do_spawn_window.jsonl", 0, nil, func() error {
			_, err := c.Do(ctx, "spawn --mark fx foot", control.WithUntil(control.WindowMappedMark("fx")), control.Timeout(20*time.Second))
			return err
		}},
		{"state_window.jsonl", 0, nil, func() error { _, err := c.State(ctx); return err }},
		{"do_target.jsonl", 0, nil, func() error {
			_, err := c.Do(ctx, "close-window", control.Target("fx"), control.Wait(control.Settled))
			return err
		}},
		{"do_target.jsonl", 1, control.ErrNoTarget, func() error {
			_, err := c.Do(ctx, "close-window", control.Target("nobody"))
			return err
		}},
		{"do_piggyback_shot.jsonl", 0, nil, func() error {
			_, err := c.Do(ctx, "focus-workspace 1", control.Wait(control.Presented), control.WithShot("HEADLESS-1"))
			return err
		}},
	}
	for i, st := range steps {
		err := st.call()
		if st.wantErr == nil {
			require.NoError(t, err, "step %d %s #%d", i, st.file, st.i)
		} else {
			require.ErrorIs(t, err, st.wantErr, "step %d %s #%d", i, st.file, st.i)
		}
	}
	raw := s.RawRequests()
	require.Len(t, raw, len(steps)+1) // hello first
	assert.Equal(t, withoutID(decodeMap(t, recorded(t, "hello.jsonl", 0))), withoutID(decodeMap(t, raw[0])), "hello")
	for i, st := range steps {
		want := withoutID(decodeMap(t, recorded(t, st.file, st.i)))
		assert.Equal(t, want, withoutID(decodeMap(t, raw[i+1])), "%s #%d", st.file, st.i)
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
				// The typed fields alone, without Raw, must agree with the
				// recording wherever they are populated.
				typed := rep.State
				typed.Raw = nil
				tb, err := json.Marshal(typed)
				require.NoError(t, err)
				assertTypedSubset(t, raw.(map[string]any), decodeMap(t, tb), fmt.Sprintf("%s #%d", file, i), "")
			}
			for _, sh := range rep.Shots {
				if sh.PNG != nil {
					img, err := png.Decode(bytes.NewReader(sh.PNG))
					require.NoError(t, err, "%s #%d: inline PNG", file, i)
					assert.Equal(t, image.Rect(0, 0, 1, 1), img.Bounds(), "%s #%d", file, i)
				}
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

// untypedWindowKeys are recorded window fields that State.Raw carries but the
// typed Window leaves out.
var untypedWindowKeys = map[string]bool{"sdr_expansion": true}

// TestGoldenWindowAndDiff checks the typed Window and Diff of the recorded
// spawn reply and the following state query against the recorded JSON: every
// recorded field is either typed with the same value or listed as untyped.
func TestGoldenWindowAndDiff(t *testing.T) {
	s := controltest.NewServer(t, "demo")
	// state.jsonl and state_window.jsonl answer the same request; replay only
	// the recordings that have a window.
	s.Replay(filepath.Join("..", "testdata", "wire", "hello.jsonl"),
		filepath.Join("..", "testdata", "wire", "do_spawn_window.jsonl"),
		filepath.Join("..", "testdata", "wire", "state_window.jsonl"))
	c := dial(t, s, "demo")
	ctx := context.Background()

	rep, err := c.Do(ctx, "spawn --mark fx foot", control.WithUntil(control.WindowMappedMark("fx")), control.Timeout(20*time.Second))
	require.NoError(t, err)
	st, err := c.State(ctx)
	require.NoError(t, err)

	recSpawn := decodeMap(t, recordedReply(t, "do_spawn_window.jsonl"))
	recState := decodeMap(t, recordedReply(t, "state_window.jsonl"))

	// Diff: values and shape.
	assert.Equal(t, control.Diff{Mapped: []uint64{1}, FocusFrom: 0, FocusTo: 1, FocusChanged: true}, rep.Diff)
	b, err := json.Marshal(rep.Diff)
	require.NoError(t, err)
	assert.Equal(t, recSpawn["diff"], decodeMap(t, b), "diff re-encodes to the recording")

	for name, got := range map[string]control.State{"spawn": rep.State, "state": st} {
		rec := recState
		if name == "spawn" {
			rec = recSpawn
		}
		recStateMap := rec["state"].(map[string]any)
		require.NotNil(t, got.Window, name)
		assert.Equal(t, uint64(1), got.FocusedID(), name)
		require.Len(t, got.Windows, 1, name)
		assert.Equal(t, *got.Window, got.Windows[0], name)

		wb, err := json.Marshal(got.Window)
		require.NoError(t, err)
		typed := decodeMap(t, wb)
		recWindow := recStateMap["window"].(map[string]any)
		for k, v := range recWindow {
			if untypedWindowKeys[k] {
				assert.NotContains(t, typed, k, "%s: %s", name, k)
				continue
			}
			assert.Contains(t, typed, k, "%s: window field %q lost", name, k)
			assert.Equal(t, v, typed[k], "%s: window field %q", name, k)
		}
		// Top-level state fields.
		for _, k := range []string{"output", "mode", "help", "stash_scope"} {
			var tb, _ = json.Marshal(got)
			assert.Equal(t, recStateMap[k], decodeMap(t, tb)[k], "%s: state field %q", name, k)
		}
		// Raw keeps what the typed part leaves out.
		raw := decodeMap(t, got.Raw)
		assert.Equal(t, recStateMap["window"], raw["window"], name)
	}
}

// assertTypedSubset checks every key of typed (the re-encoded typed state)
// against the recording, descending into objects and arrays. Typed omits
// recorded keys it does not model; those are skipped, but a key it does carry
// must hold the recorded value. The one key typed always carries but the
// server may omit is a window's rect; see absentRect.
func assertTypedSubset(t *testing.T, recorded, typed map[string]any, where, path string) {
	t.Helper()
	for k, tv := range typed {
		rv, ok := recorded[k]
		if !ok {
			if absentRect(path, k, tv) {
				continue
			}
			t.Errorf("%s: typed key %q is not in the recording", where, k)
			continue
		}
		subsetValue(t, rv, tv, where+"."+k, path+"."+k)
	}
}

// absentRect reports a window rect that typed encodes as null and the
// recording lacks. The protocol gives rect to floating windows only: tiled and
// stashed windows have none, so its absence is not a lost field.
func absentRect(path, key string, value any) bool {
	return (path == ".window" || path == ".windows[]") && key == "rect" && value == nil
}

func subsetValue(t *testing.T, rv, tv any, where, path string) {
	t.Helper()
	switch x := tv.(type) {
	case map[string]any:
		r, ok := rv.(map[string]any)
		if !ok {
			t.Errorf("%s: recorded value is %T, typed is an object", where, rv)
			return
		}
		assertTypedSubset(t, r, x, where, path)
	case []any:
		r, ok := rv.([]any)
		if !ok {
			// typed encodes an absent list as [], the server as null
			if rv == nil && len(x) == 0 {
				return
			}
			t.Errorf("%s: recorded value is %T, typed is an array", where, rv)
			return
		}
		if len(r) != len(x) {
			t.Errorf("%s: %d recorded elements, %d typed", where, len(r), len(x))
			return
		}
		for i := range x {
			subsetValue(t, r[i], x[i], fmt.Sprintf("%s[%d]", where, i), path+"[]")
		}
	default:
		if !reflect.DeepEqual(rv, tv) {
			t.Errorf("%s: recorded %v, typed %v", where, rv, tv)
		}
	}
}
