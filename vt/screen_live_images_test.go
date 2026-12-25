package vt

import (
	"testing"

	"github.com/stretchr/testify/require"
)

// TestHasUnsavedImagesFollowsPlacements covers images that scroll, are erased
// or are left behind, on a screen with a history and known cell pixels.
func TestHasUnsavedImagesFollowsPlacements(t *testing.T) {
	const (
		// An image without an id: only its placement keeps it.
		unnamed = "\x1b_Ga=T,f=24,s=1,v=1,c=1,r=1,C=1;AAAA\x1b\\"
		named   = "\x1b_Ga=T,i=7,f=24,s=1,v=1,c=1,r=1,C=1;AAAA\x1b\\"
		scroll  = "\x1b[3;1H\n\n\n\n" // past the three rows of the screen
		pending = "\x1b_Ga=t,f=24,s=2,v=1,m=1;AAAA\x1b\\"
	)
	out := func(data string) func(*Screen) { return func(s *Screen) { s.Write([]byte(data)) } }
	resize := func(s *Screen) { s.Resize(12, 4) }
	tests := []struct {
		name       string
		steps      []func(*Screen)
		placements uint64
		want       bool
	}{
		{"in the scrollback", []func(*Screen){out(named + scroll)}, 1, true},
		{"scrolled past the history", []func(*Screen){out(unnamed + scroll + "\n\n\n\n\n\n\n\n")}, 0, false},
		{"ED 2 removes a visible image", []func(*Screen){out(unnamed + "\x1b[2J")}, 0, true},
		{"ED 2 keeps the scrollback", []func(*Screen){out(unnamed + scroll + "\x1b[2J")}, 1, true},
		{"ED 3 removes the scrollback", []func(*Screen){out(named + scroll + "\x1b[3J")}, 0, true},
		{"ED 3 keeps the screen", []func(*Screen){out(named + "\x1b[3J")}, 1, true},
		{"ED 3 keeps a pending upload", []func(*Screen){out(pending + "\x1b[3J")}, 0, true},
		{"deleted after ED 3", []func(*Screen){out(named + scroll + "\x1b[3J\x1b_Ga=d,d=I,i=7\x1b\\")}, 0, false},
		{"resize keeps placements", []func(*Screen){out(named), resize}, 1, true},
		{"resize aborts an upload", []func(*Screen){out(pending), resize}, 0, false},
		{"alternate screen over the scrollback", []func(*Screen){out(named + scroll + "\x1b[?1049h")}, 0, true},
		{"back from the alternate screen", []func(*Screen){out(named + scroll + "\x1b[?1049h\x1b[?1049l")}, 1, true},
		{"alternate upload left behind", []func(*Screen){out("\x1b[?1049h" + pending + "\x1b[?1049l")}, 0, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			s := NewScreenWithHistory(10, 3, HistoryConfig{MaxRows: 5})
			s.SetGeometry(Geometry{Cols: 10, Rows: 3, PixelWidth: 100, PixelHeight: 60})
			for _, step := range tt.steps {
				step(s)
			}
			require.Equal(t, tt.placements, s.GraphicsSnapshot().Usage().Placements, "of the active screen")
			require.Equal(t, tt.want, s.HasUnsavedImages())
		})
	}
}
