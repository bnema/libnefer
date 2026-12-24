package text

import "testing"

// A path the system refuses, for root too, is reported, not ignored.
func TestDirectorySourceUnreadablePath(t *testing.T) {
	src := DirectorySource("bad\x00path")
	if _, err := src.Fonts(); err == nil {
		t.Fatal("Fonts accepted an invalid path")
	}
	if c, err := Load(src); err == nil {
		t.Fatalf("Load accepted an invalid path: %d faces", len(c.Faces))
	}
}
