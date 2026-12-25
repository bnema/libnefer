package vt

import (
	"testing"

	"bnema.dev/libnefer/vt/graphics"
	"bnema.dev/libnefer/vt/protocol/kittygraphics"
	"github.com/stretchr/testify/require"
)

// TestUploadEndedByTheSessionLeavesNoDisplay covers uploads that end without
// their last chunk: the next image must not obey their controls.
func TestUploadEndedByTheSessionLeavesNoDisplay(t *testing.T) {
	// A displayed upload of four columns and three rows, never finished.
	const begin = "\x1b_Ga=T,f=24,s=2,v=1,c=4,r=3,m=1;AAAA\x1b\\"
	// An image of one cell, its action left to the default.
	const next = "\x1b_Gf=24,s=1,v=1;AAAA\x1b\\"
	tests := []struct{ name, end string }{
		{"delete visible", "\x1b_Ga=d\x1b\\"},
		{"delete all", "\x1b_Ga=d,d=A\x1b\\"},
		{"delete of a missing image", "\x1b_Ga=d,d=i,i=9\x1b\\"},
		{"delete with a payload", "\x1b_Ga=d;AAAA\x1b\\"},
		{"interleaved command", "\x1b_Ga=q,i=9,f=24,s=1,v=1;AAAA\x1b\\"},
		{"bad last chunk", "\x1b_Gm=0;!!!!\x1b\\"},
		{"wrong size", "\x1b_Gm=0;\x1b\\"},
		{"erase screen", "\x1b[2J"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			s := NewScreen(10, 5)
			s.SetGeometry(Geometry{Cols: 10, Rows: 5, PixelWidth: 100, PixelHeight: 100})
			s.Write([]byte(begin))
			require.True(t, s.HasUnsavedImages())
			s.Write([]byte(tt.end))
			require.Nil(t, s.kittyPendingDisplay)
			require.False(t, s.HasUnsavedImages())
			s.Write([]byte(next))
			require.Equal(t, [2]int{0, 0}, [2]int{s.Row, s.Col}, "a stored image does not move the cursor")
		})
	}
}

// TestRefusedPlacementLeavesNoDisplay covers a display refused by the quota of
// placements, and a put announcing more chunks.
func TestRefusedPlacementLeavesNoDisplay(t *testing.T) {
	const image = "\x1b_Ga=t,i=1,f=24,s=1,v=1;AAAA\x1b\\"
	s := NewScreen(10, 5)
	s.Write([]byte(image + "\x1b_Ga=p,i=1,m=1,C=1\x1b\\"))
	require.Nil(t, s.kittyPendingDisplay)

	// A scene of its own, to reach the quota with few placements.
	scene := graphics.NewScene(graphics.Limits{MaxPlacements: 2})
	s.graphics = &screenGraphicsState{scene: scene, kitty: kittygraphics.NewSession(scene)}
	s.Write([]byte(image + "\x1b_Ga=p,i=1,C=1\x1b\\\x1b_Ga=p,i=1,C=1\x1b\\"))
	require.Equal(t, uint64(2), scene.Usage().Placements)
	s.Write([]byte("\x1b_Ga=T,f=24,s=2,v=1,m=1;AAAA\x1b\\\x1b_Gm=0;AAAA\x1b\\"))
	require.Nil(t, s.kittyPendingDisplay)
}
