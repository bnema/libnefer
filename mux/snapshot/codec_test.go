package snapshot

import (
	"bytes"
	"errors"
	"testing"

	"bnema.dev/libnefer/mux/layout"
)

func TestPayloadReaderGetBytes(t *testing.T) {
	for _, tc := range []struct {
		name      string
		input     []byte
		n         int
		want      []byte
		remaining []byte
		wantErr   error
	}{
		{name: "reads and advances", input: []byte{1, 2, 3}, n: 2, want: []byte{1, 2}, remaining: []byte{3}},
		{name: "reads empty", input: []byte{1}, n: 0, want: []byte{}, remaining: []byte{1}},
		{name: "short payload does not advance", input: []byte{1}, n: 2, remaining: []byte{1}, wantErr: ErrShortPayload},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := payloadReader{b: append([]byte(nil), tc.input...)}
			got, err := r.getBytes(tc.n)
			if !errors.Is(err, tc.wantErr) {
				t.Fatalf("getBytes(%d) error = %v, want %v", tc.n, err, tc.wantErr)
			}
			if !bytes.Equal(got, tc.want) {
				t.Fatalf("getBytes(%d) = %v, want %v", tc.n, got, tc.want)
			}
			if !bytes.Equal(r.b, tc.remaining) {
				t.Fatalf("remaining bytes = %v, want %v", r.b, tc.remaining)
			}
		})
	}
}

func TestManifestActiveTabMustBeExact(t *testing.T) {
	for _, tc := range []struct {
		name   string
		active uint16
		tabs   int
		valid  bool
	}{
		{name: "zero tabs active zero", valid: true},
		{name: "zero tabs active nonzero", active: 1},
		{name: "active in range", tabs: 1, valid: true},
		{name: "active past end", tabs: 1, active: 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m := testManifest(layout.NewTree("one"), nil)
			m.Active, m.Tabs = tc.active, m.Tabs[:tc.tabs]
			_, err := MarshalManifest(m)
			if (err == nil) != tc.valid || (err != nil && !errors.Is(err, ErrInvalidData)) {
				t.Fatalf("MarshalManifest() error = %v, valid=%v", err, tc.valid)
			}
		})
	}
}

func TestManifestRejectsProcessWithoutArgv(t *testing.T) {
	_, err := MarshalManifest(testManifest(layout.NewTree("one"), &Process{Strategy: "generic"}))
	if !errors.Is(err, ErrInvalidData) {
		t.Fatalf("MarshalManifest() error = %v, want %v", err, ErrInvalidData)
	}
}

func TestManifestNilTreeAndRootDoNotMaterializeLeaf(t *testing.T) {
	for _, tree := range []*layout.Tree{nil, {}} {
		m := testManifest(tree, nil)
		m.Tabs[0].Focus = ""
		data, err := MarshalManifest(m)
		if err != nil {
			t.Fatal(err)
		}
		got, err := UnmarshalManifest(data)
		if err != nil {
			t.Fatal(err)
		}
		if got.Tabs[0].Tree == nil || got.Tabs[0].Tree.Root != nil {
			t.Fatalf("tree = %#v, want nonnil tree with nil root", got.Tabs[0].Tree)
		}
	}
}
