package snapshot

import (
	"encoding/binary"
	"hash/crc32"
	"math"
	"testing"

	"bnema.dev/libnefer/mux/layout"
)

func TestManifestGrammarRoundTrip(t *testing.T) {
	for _, tc := range []struct {
		name string
		tree *layout.Tree
		proc *Process
	}{
		{"split without process", &layout.Tree{Root: &layout.Node{Kind: layout.Split, Dir: layout.Horizontal, Children: []*layout.Node{layout.NewLeaf("one"), layout.NewLeaf("two")}}}, nil},
		{"stack with process argv", &layout.Tree{Root: &layout.Node{Kind: layout.Stack, Expanded: "one", Children: []*layout.Node{layout.NewLeaf("one"), layout.NewLeaf("two")}}}, &Process{Argv: []string{"sh", "-c", "echo"}, Strategy: "restore", Opts: ProcessOpts{AgentSessionID: "agent"}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			encoded, err := MarshalManifest(testManifest(tc.tree, tc.proc))
			if err != nil {
				t.Fatal(err)
			}
			got, err := UnmarshalManifest(encoded)
			if err != nil {
				t.Fatal(err)
			}
			if got.Tabs[0].Tree.Root.Kind != tc.tree.Root.Kind || (got.Tabs[0].Panes[0].Process == nil) != (tc.proc == nil) {
				t.Fatalf("decoded tree/process = %#v/%#v", got.Tabs[0].Tree, got.Tabs[0].Panes[0].Process)
			}
		})
	}
}

func TestManifestEnvelopePreflightParity(t *testing.T) {
	encoded, err := MarshalManifest(testManifest(layout.NewTree("one"), nil))
	if err != nil {
		t.Fatal(err)
	}
	nameOffset, nodeKindOffset := manifestFieldOffsets(t, encoded)
	mutations := []struct {
		name string
		edit func([]byte) []byte
	}{
		{"valid", func(b []byte) []byte { return b }},
		{"magic", func(b []byte) []byte { b[0] ^= 1; return b }},
		{"version", func(b []byte) []byte { binary.BigEndian.PutUint16(b[4:6], ManifestVersion+1); return b }},
		{"flags", func(b []byte) []byte { b[7] = 1; return b }},
		{"body length", func(b []byte) []byte { binary.BigEndian.PutUint32(b[8:12], uint32(len(b))); return b }},
		{"crc", func(b []byte) []byte { b[12] ^= 1; return b }},
		{"trailing", func(b []byte) []byte { return append(b, 0) }},
		{"body name", func(b []byte) []byte {
			b[nameOffset] = 0
			binary.BigEndian.PutUint32(b[12:16], checksum(b[16:]))
			return b
		}},
		{"body generation", func(b []byte) []byte {
			clear(b[manifestHeaderSize : manifestHeaderSize+8])
			binary.BigEndian.PutUint32(b[12:16], checksum(b[16:]))
			return b
		}},
		{"body node kind", func(b []byte) []byte {
			b[nodeKindOffset] = 99
			binary.BigEndian.PutUint32(b[12:16], checksum(b[16:]))
			return b
		}},
	}
	for _, tc := range mutations {
		t.Run(tc.name, func(t *testing.T) {
			candidate := tc.edit(append([]byte(nil), encoded...))
			_, decodeErr := UnmarshalManifest(candidate)
			preflightErr := preflightManifestEnvelope(candidate)
			uncheckedErr := decodeManifestEnvelope(candidate)
			if (decodeErr == nil) != (preflightErr == nil) || (preflightErr == nil) != (uncheckedErr == nil) {
				t.Fatalf("preflight error = %v, unchecked decode error = %v, decode error = %v", preflightErr, uncheckedErr, decodeErr)
			}
		})
	}
}

func manifestFieldOffsets(t *testing.T, encoded []byte) (nameOffset, nodeKindOffset int) {
	t.Helper()
	r := payloadReader{b: encoded[manifestHeaderSize:]}
	must := func(err error) {
		if err != nil {
			t.Fatal(err)
		}
	}
	_, err := r.getUint64()
	must(err)
	if len(r.b) < len(IncarnationID{}) {
		t.Fatalf("manifest body has %d incarnation bytes, want at least %d", len(r.b), len(IncarnationID{}))
	}
	r.b = r.b[len(IncarnationID{}):]
	_, err = r.getUint8()
	must(err)
	nameLengthOffset := len(encoded) - len(r.b)
	name, err := r.getString()
	must(err)
	nameOffset = nameLengthOffset + 2
	if len(name) == 0 {
		t.Fatal("test manifest has empty name")
	}
	_, err = r.getUint64()
	must(err)
	_, err = r.getUint16()
	must(err)
	_, err = r.getUint16()
	must(err)
	_, err = r.getString()
	must(err)
	_, err = r.getUint16()
	must(err)
	_, err = r.getUint16()
	must(err)
	_, err = r.getUint64()
	must(err)
	_, err = r.getString()
	must(err)
	nodeKindOffset = len(encoded) - len(r.b)
	const wantName = "named"
	if nameOffset < 0 || nameOffset+len(wantName) > len(encoded) || string(encoded[nameOffset:nameOffset+len(wantName)]) != wantName {
		t.Fatalf("name offset %d does not point to %q", nameOffset, wantName)
	}
	if nodeKindOffset < 0 || nodeKindOffset >= len(encoded) || encoded[nodeKindOffset] != manifestNodeLeaf {
		t.Fatalf("node kind offset %d does not point to leaf kind", nodeKindOffset)
	}
	return nameOffset, nodeKindOffset
}

func TestManifestObjectRefKinds(t *testing.T) {
	for _, tc := range []struct {
		name  string
		got   ObjectKind
		want  ObjectKind
		valid bool
	}{
		{"chunk", HistoryChunk, HistoryChunk, true},
		{"tail", HistoryTail, HistoryTail, true},
		{"transcript", RecoveryTranscript, RecoveryTranscript, true},
		{"invalid", ObjectKind(99), RecoveryTranscript, false},
		{"wrong role", HistoryTail, RecoveryTranscript, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var w payloadWriter
			writeObjectRef(&w, ObjectRef{Kind: tc.got, Digest: Digest{1}, Size: minObjectEnvelopeSize})
			err := preflightObjectRef(&payloadReader{b: w.b}, tc.want)
			if (err == nil) != tc.valid {
				t.Fatalf("preflightObjectRef() error = %v, valid=%v", err, tc.valid)
			}
		})
	}
}

func TestManifestPreflightHostileDeclarations(t *testing.T) {
	for _, tc := range []struct {
		name string
		fn   func(*payloadReader, *manifestPreflightBudget) error
		body []byte
	}{
		{"string length", func(r *payloadReader, b *manifestPreflightBudget) error { return skipManifestString(r, b) }, []byte{0, 1}},
		{"tree children", func(r *payloadReader, b *manifestPreflightBudget) error {
			return preflightManifestNode(r, 0, true, b, nil)
		}, []byte{manifestNodeSplit, byte(layout.Horizontal), 0xff, 0xff}},
		{"nil child", func(r *payloadReader, b *manifestPreflightBudget) error {
			return preflightManifestNode(r, 1, false, b, nil)
		}, []byte{manifestNodeNil}},
		{"process declaration", func(r *payloadReader, b *manifestPreflightBudget) error { return preflightManifestProcess(r, b) }, []byte{processPresent, 0, 1, 0, 2, 'x'}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := tc.fn(&payloadReader{b: tc.body}, &manifestPreflightBudget{})
			if err == nil {
				t.Fatal("hostile declaration accepted")
			}
		})
	}
}

func TestSkipManifestStringDoesNotAllocate(t *testing.T) {
	raw := make([]byte, 2+1024)
	binary.BigEndian.PutUint16(raw, 1024)
	if allocations := testing.AllocsPerRun(100, func() {
		r := payloadReader{b: raw}
		if err := skipManifestString(&r, &manifestPreflightBudget{}); err != nil {
			t.Fatal(err)
		}
	}); allocations != 0 {
		t.Fatalf("skipManifestString allocations = %v, want 0", allocations)
	}
}

func preflightManifestEnvelope(encoded []byte) error {
	body, err := unmarshalManifestEnvelope(encoded, manifestMagic)
	if err != nil {
		return err
	}
	return preflightManifest(body)
}

func decodeManifestEnvelope(encoded []byte) error {
	body, err := unmarshalManifestEnvelope(encoded, manifestMagic)
	if err != nil {
		return err
	}
	_, err = decodeManifest(body)
	return err
}

func checksum(body []byte) uint32 {
	return crc32.ChecksumIEEE(body)
}

func testManifest(tree *layout.Tree, process *Process) Manifest {
	return Manifest{Generation: 1, IncarnationID: IncarnationID{1}, Name: "named", Tabs: []ManifestTab{{
		StableID: "tab", Cols: 80, Rows: 24, Focus: "one", Tree: tree,
		Panes: []ManifestPane{
			{ID: "one", StableID: "one", Cwd: "/one", Sealed: []ObjectRef{{Kind: HistoryChunk, Digest: Digest{1}, Size: minObjectEnvelopeSize}}, Tail: ObjectRef{Kind: HistoryTail, Digest: Digest{2}, Size: minObjectEnvelopeSize}, Transcript: ObjectRef{Kind: RecoveryTranscript, Digest: Digest{3}, Size: minObjectEnvelopeSize}, Process: process},
			{ID: "two", StableID: "two", Cwd: "/two", Tail: ObjectRef{Kind: HistoryTail, Digest: Digest{4}, Size: minObjectEnvelopeSize}, Transcript: ObjectRef{Kind: RecoveryTranscript, Digest: Digest{5}, Size: minObjectEnvelopeSize}},
		},
	}}}
}

// Every rule on the content of a manifest holds on both sides: MarshalManifest
// refuses it, and the preflight refuses the same payload before it is decoded.
func TestManifestRules(t *testing.T) {
	leaf := func(id layout.PaneID) *layout.Node { return layout.NewLeaf(id) }
	split := func(dir layout.SplitDir, children ...*layout.Node) *layout.Node {
		return &layout.Node{Kind: layout.Split, Dir: dir, Children: children}
	}
	deep := leaf("one")
	for range maxTreeDepth + 1 {
		deep = split(layout.Horizontal, deep)
	}
	for _, tc := range []struct {
		name                   string
		edit                   func(*ManifestTab)
		marshalErr, payloadErr string
	}{
		{"empty pane ID", func(tab *ManifestTab) { tab.Panes[1].ID = "" }, "snapshot: invalid data: empty pane ID", ""},
		{"duplicate pane ID", func(tab *ManifestTab) { tab.Panes[1].ID = "one" }, "snapshot: invalid data: duplicate pane ID", ""},
		{"unknown focus", func(tab *ManifestTab) { tab.Focus = "gone" }, ErrUnknownPane.Error(), ""},
		{"unknown leaf", func(tab *ManifestTab) { tab.Tree.Root = leaf("gone") }, ErrUnknownPane.Error(), ""},
		{"unknown expanded pane", func(tab *ManifestTab) {
			tab.Tree.Root = &layout.Node{Kind: layout.Stack, Expanded: "gone", Children: []*layout.Node{leaf("one")}}
		}, ErrUnknownPane.Error(), ""},
		{"split direction", func(tab *ManifestTab) { tab.Tree.Root = split(99, leaf("one")) }, "snapshot: invalid data: split dir", ""},
		{"depth", func(tab *ManifestTab) { tab.Tree.Root = deep }, "snapshot: invalid data: tree depth", "snapshot: invalid data: tree resource declaration"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m := testManifest(&layout.Tree{Root: leaf("one")}, nil)
			tc.edit(&m.Tabs[0])
			_, err := MarshalManifest(m)
			requireErrorText(t, err, tc.marshalErr)
			body, err := encodeManifest(m)
			if err != nil {
				t.Fatal(err)
			}
			if tc.payloadErr == "" {
				tc.payloadErr = tc.marshalErr
			}
			requireErrorText(t, preflightManifest(body), tc.payloadErr)
		})
	}
}

// Counts are checked against what remains of the payload, and every decoded
// slice and string against the allocation budget, before anything is allocated.
func TestManifestPreflightBounds(t *testing.T) {
	payload := func(write func(*payloadWriter)) []byte {
		var w payloadWriter
		write(&w)
		return w.b
	}
	strings := func(w *payloadWriter, n int) {
		for range n {
			_ = w.putString("")
		}
	}
	// A tab up to its pane count, and a pane up to its sealed count.
	tab := func(panes uint16) []byte {
		return payload(func(w *payloadWriter) {
			strings(w, 1)
			w.putUint16(1)
			w.putUint16(1)
			w.putUint64(0)
			strings(w, 1)
			w.putUint8(manifestNodeNil)
			w.putUint16(panes)
			w.b = append(w.b, 0, 0)
		})
	}
	pane := func(sealed uint16) []byte {
		return payload(func(w *payloadWriter) {
			strings(w, 3)
			w.putUint16(sealed)
			writeObjectRef(w, ObjectRef{})
		})
	}
	tabs := payload(func(w *payloadWriter) {
		w.putUint64(1)
		w.b = append(w.b, make([]byte, len(IncarnationID{}))...)
		w.b[8] = 1
		w.putUint8(0)
		_ = w.putString("name")
		w.putUint64(0)
		w.putUint16(0)
		w.putUint16(math.MaxUint16)
	})
	whole := func(r *payloadReader, _ *manifestPreflightBudget) error { return preflightManifest(r.b) }
	node := func(r *payloadReader, b *manifestPreflightBudget) error {
		return preflightManifestNode(r, 0, true, b, nil)
	}
	str := skipManifestString
	paneRefs := func(r *payloadReader, b *manifestPreflightBudget) error {
		_, err := preflightManifestPane(r, b)
		return err
	}
	tabList := func(r *payloadReader, b *manifestPreflightBudget) error { return preflightManifestTabs(r, b, 0) }
	const unlimited = maxSnapshotDecodedAllocation
	for _, tc := range []struct {
		name  string
		parse func(*payloadReader, *manifestPreflightBudget) error
		body  []byte
		left  uint64 // of the allocation budget
		want  string
	}{
		{"tab count", whole, tabs, unlimited, "tab allocation"},
		{"pane count", preflightManifestTab, tab(math.MaxUint16), unlimited, "pane allocation"},
		{"sealed count", paneRefs, pane(math.MaxUint16), unlimited, "sealed allocation"},
		{"no argument", preflightManifestProcess, []byte{processPresent, 0, 0}, unlimited, "process argv"},
		{"string budget", str, []byte{0, 0}, 15, "string allocation"},
		{"node budget", node, []byte{manifestNodeNil}, 127, "tree resource declaration"},
		{"tab budget", tabList, []byte{0, 1, 0, 0}, 127, "tab allocation"},
		// What precedes the slice costs 160 and 48.
		{"pane budget", preflightManifestTab, tab(1), 160 + 255, "pane allocation"},
		{"sealed budget", paneRefs, pane(1), 48 + 47, "sealed allocation"},
		{"argument budget", preflightManifestProcess, []byte{processPresent, 0, 1, 0, 0}, 15, "process argv"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			budget := manifestPreflightBudget{allocation: maxSnapshotDecodedAllocation - tc.left}
			requireErrorText(t, tc.parse(&payloadReader{b: tc.body}, &budget), "snapshot: invalid data: "+tc.want)
		})
	}
}

func requireErrorText(t *testing.T, err error, want string) {
	t.Helper()
	if err == nil || err.Error() != want {
		t.Fatalf("error = %v, want %q", err, want)
	}
}
