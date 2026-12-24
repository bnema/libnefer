package kittygraphics

import (
	"encoding/base64"
	"testing"

	"bnema.dev/libnefer/vt/graphics"
)

// rgba is the base64 payload of a blank RGBA image of the given pixel count.
func rgba(pixels int) string {
	return base64.StdEncoding.EncodeToString(make([]byte, 4*pixels))
}

// send feeds one APC and returns the response bytes and the error.
func send(s *Session, header, payload string) (string, error) {
	result, err := s.Feed(apc(header, payload))
	return string(result.Bytes()), err
}

func mustSend(t *testing.T, s *Session, header, payload string) {
	t.Helper()
	if _, err := send(s, header, payload); err != nil {
		t.Fatalf("%s: %v", header, err)
	}
}

// A put with the same i and p replaces the placement; an omitted z is 0.
func TestRePutWithoutZResetsLayer(t *testing.T) {
	scene := graphics.NewScene(graphics.Limits{})
	s := NewSession(scene)
	mustSend(t, s, "a=t,i=1,f=32,s=1,v=1", rgba(1))
	mustSend(t, s, "a=p,i=1,p=1,z=5", "")
	mustSend(t, s, "a=p,i=1,p=1", "")
	got := scene.Snapshot().Placements()
	if len(got) != 1 || got[0].Layer() != 0 {
		t.Fatalf("placements = %#v, want one at z=0", got)
	}
}
