package snapshot

import (
	"errors"
	"testing"

	"bnema.dev/libnefer/mux/layout"
)

func TestManifestTreeDepthLimit(t *testing.T) {
	nested := func(depth int) *layout.Tree {
		node := layout.NewLeaf("one")
		for range depth {
			node = &layout.Node{Kind: layout.Split, Dir: layout.Horizontal, Children: []*layout.Node{node}}
		}
		return &layout.Tree{Root: node}
	}
	cycle := &layout.Node{Kind: layout.Split, Dir: layout.Horizontal}
	cycle.Children = []*layout.Node{cycle, cycle}

	encoded, err := MarshalManifest(testManifest(nested(64), nil))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := UnmarshalManifest(encoded); err != nil {
		t.Fatal(err)
	}
	if _, err := MarshalManifest(testManifest(nested(65), nil)); !errors.Is(err, ErrInvalidData) {
		t.Fatalf("too deep: MarshalManifest() error = %v, want invalid data", err)
	}
	// Without a limit, a cycle would overflow the stack.
	if _, err := MarshalManifest(testManifest(&layout.Tree{Root: cycle}, nil)); !errors.Is(err, ErrInvalidData) {
		t.Fatalf("cycle: MarshalManifest() error = %v, want invalid data", err)
	}
}
