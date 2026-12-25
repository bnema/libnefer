package snapshot

import (
	"testing"

	"bnema.dev/libnefer/mux/layout"
)

// The targets fuzz bodies and wrap them, as a mutated envelope fails its
// checksum.

// seedManifest returns a manifest with a weighted stack and a process.
func seedManifest(f *testing.F) []byte {
	f.Helper()
	tree := &layout.Tree{Root: &layout.Node{Kind: layout.Stack, Expanded: "one", Children: []*layout.Node{
		{Kind: layout.Leaf, Leaf: "one", Weight: 2}, layout.NewLeaf("two"),
	}}}
	data, err := MarshalManifest(testManifest(tree, &Process{Argv: []string{"sh"}, Strategy: "exact"}))
	if err != nil {
		f.Fatal(err)
	}
	return data
}

// What UnmarshalManifest accepts, MarshalManifest encodes again.
func FuzzUnmarshalManifest(f *testing.F) {
	f.Add(seedManifest(f)[manifestHeaderSize:])
	f.Fuzz(func(t *testing.T, body []byte) {
		data, err := marshalManifestEnvelope(manifestMagic, body)
		if err != nil {
			t.Skip(err)
		}
		manifest, err := UnmarshalManifest(data)
		if err != nil {
			return
		}
		encoded, err := MarshalManifest(manifest)
		if err != nil {
			t.Fatalf("MarshalManifest() of a decoded manifest: %v", err)
		}
		if _, err := UnmarshalManifest(encoded); err != nil {
			t.Fatalf("UnmarshalManifest() of an encoded manifest: %v", err)
		}
	})
}

// An object that inflates passes PreflightObject with the same kind.
func FuzzUnmarshalObject(f *testing.F) {
	for _, kind := range []ObjectKind{HistoryChunk, HistoryTail, RecoveryTranscript} {
		object, err := MarshalObject(kind, []byte("canonical-vt"))
		if err != nil {
			f.Fatal(err)
		}
		f.Add(object.Data[manifestHeaderSize:])
	}
	f.Fuzz(func(t *testing.T, body []byte) {
		data, err := marshalManifestEnvelope(objectMagic, body)
		if err != nil {
			t.Skip(err)
		}
		kind, payload, err := UnmarshalObject(data)
		if err != nil {
			return
		}
		framed, err := PreflightObject(data)
		if err != nil || framed != kind || len(payload) == 0 {
			t.Fatalf("PreflightObject() = %v, %v for kind %v and %d bytes", framed, err, kind, len(payload))
		}
	})
}
