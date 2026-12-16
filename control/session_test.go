package control_test

import (
	"errors"
	"strings"
	"testing"

	"bnema.dev/libnefer/control"
)

func TestParseSessionID(t *testing.T) {
	tests := []struct {
		name string
		in   string
		ok   bool
	}{
		{"simple", "demo", true},
		{"digits and dash", "nv01-fixtures", true},
		{"one char", "a", true},
		{"32 chars", strings.Repeat("a", 32), true},
		{"digit first", "0a", true},
		{"empty", "", false},
		{"33 chars", strings.Repeat("a", 33), false},
		{"leading dash", "-a", false},
		{"uppercase", "Demo", false},
		{"slash", "a/b", false},
		{"dot dot", "..", false},
		{"underscore", "a_b", false},
		{"space", "a b", false},
		{"nul", "a\x00", false},
		{"non-ascii", "é", false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			id, err := control.ParseSessionID(tt.in)
			if tt.ok {
				if err != nil || string(id) != tt.in {
					t.Fatalf("got (%q, %v)", id, err)
				}
				return
			}
			if !errors.Is(err, control.ErrInvalidArgument) {
				t.Fatalf("err = %v, want ErrInvalidArgument", err)
			}
		})
	}
}

func TestSocketPath(t *testing.T) {
	got := control.SocketPath("/run/user/1000", "demo")
	want := "/run/user/1000/neferwl/sessions/demo/control.sock"
	if got != want {
		t.Fatalf("got %q, want %q", got, want)
	}
}
