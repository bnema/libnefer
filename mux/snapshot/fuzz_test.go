package snapshot

import (
	"io/fs"
	"os"
	"path/filepath"
	"testing"
)

// seedGolden adds the body of each golden file that match accepts. The targets
// fuzz bodies and wrap them, as a mutated envelope fails its checksum.
func seedGolden(f *testing.F, match func(path string) bool) {
	f.Helper()
	golden := os.DirFS("store/testdata/golden-repository")
	seeds := 0
	err := fs.WalkDir(golden, ".", func(path string, entry fs.DirEntry, err error) error {
		if err != nil || entry.IsDir() || !match(path) {
			return err
		}
		data, err := fs.ReadFile(golden, path)
		if err != nil {
			return err
		}
		f.Add(data[manifestHeaderSize:])
		seeds++
		return nil
	})
	if err != nil || seeds == 0 {
		f.Fatalf("golden seeds: %d, %v", seeds, err)
	}
}

// What UnmarshalManifest accepts, MarshalManifest encodes again.
func FuzzUnmarshalManifest(f *testing.F) {
	seedGolden(f, func(path string) bool { return filepath.Ext(path) == ".manifest" })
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
	// Object files are named by their digest, without extension.
	seedGolden(f, func(path string) bool { return len(filepath.Base(path)) == 2*len(Digest{}) })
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
