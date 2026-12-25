package kittygraphics

import (
	"fmt"
	"testing"

	"bnema.dev/libnefer/vt/graphics"
)

// sessionWithKeys returns a session whose key index exists, as after the first
// placement which a scroll expired.
func sessionWithKeys(t *testing.T, limits graphics.Limits) (*Session, *graphics.Scene) {
	t.Helper()
	scene := graphics.NewScene(limits)
	s := NewSession(scene)
	mustSend(t, s, "a=T,i=1000,p=1,f=32,s=1,v=1", rgba(1))
	if err := s.ScrollPlacements(-10, 0); err != nil {
		t.Fatal(err)
	}
	if s.placementKeys == nil {
		t.Fatal("no key index")
	}
	return s, scene
}

// Every way a placement goes away leaves the key index bounded by what is left.
func TestPlacementKeysStayBounded(t *testing.T) {
	const frames = 500
	for name, tt := range map[string]struct {
		limits graphics.Limits
		frame  func(*testing.T, *Session, *graphics.Scene, int)
	}{
		"d=a": {frame: func(t *testing.T, s *Session, _ *graphics.Scene, _ int) {
			mustSend(t, s, "a=T,i=1,p=1,f=32,s=1,v=1", rgba(1))
			mustSend(t, s, "a=d", "")
		}},
		"d=A": {frame: func(t *testing.T, s *Session, _ *graphics.Scene, _ int) {
			mustSend(t, s, "a=T,f=32,s=1,v=1", rgba(1))
			mustSend(t, s, "a=d,d=A", "")
		}},
		"d=i": {frame: func(t *testing.T, s *Session, _ *graphics.Scene, _ int) {
			mustSend(t, s, "a=T,i=1,f=32,s=1,v=1", rgba(1))
			mustSend(t, s, "a=d,d=i,i=1", "")
		}},
		"d=I": {frame: func(t *testing.T, s *Session, _ *graphics.Scene, _ int) {
			mustSend(t, s, "a=T,i=1,p=1,f=32,s=1,v=1", rgba(1))
			mustSend(t, s, "a=d,d=I,i=1,p=1", "")
		}},
		"d=N": {frame: func(t *testing.T, s *Session, _ *graphics.Scene, _ int) {
			mustSend(t, s, "a=T,I=7,f=32,s=1,v=1", rgba(1))
			mustSend(t, s, "a=d,d=N,I=7", "")
		}},
		"erase scrollback": {frame: func(t *testing.T, s *Session, scene *graphics.Scene, _ int) {
			mustSend(t, s, "a=T,i=1,p=1,f=32,s=1,v=1", rgba(1))
			id, _ := s.Placement(1, 1)
			if err := scene.MovePlacement(id, graphics.PixelRect{Y: -5, Width: 1, Height: 1}); err != nil {
				t.Fatal(err)
			}
			if err := s.DeleteScrollbackPlacements(); err != nil {
				t.Fatal(err)
			}
		}},
		"eviction": {limits: graphics.Limits{MaxAssets: 2}, frame: func(t *testing.T, s *Session, _ *graphics.Scene, i int) {
			mustSend(t, s, fmt.Sprintf("a=T,i=%d,f=32,s=1,v=1", i+1), rgba(1))
			mustSend(t, s, "a=d", "")
		}},
		"replacement": {frame: func(t *testing.T, s *Session, _ *graphics.Scene, _ int) {
			mustSend(t, s, "a=T,i=1,f=32,s=1,v=1", rgba(1))
		}},
	} {
		t.Run(name, func(t *testing.T) {
			s, scene := sessionWithKeys(t, tt.limits)
			for i := range frames {
				tt.frame(t, s, scene, i)
				// The bound in place, plus the entry it may add after checking.
				if limit := 2*len(s.placements) + 68; len(s.placementKeys) > limit {
					t.Fatalf("frame %d: %d keys for %d placements", i, len(s.placementKeys), len(s.placements))
				}
			}
		})
	}
}

// A scroll which expires placements also lets go of the keys of those deleted
// since the index was built.
func TestScrollRebuildsStalePlacementKeys(t *testing.T) {
	scene := graphics.NewScene(graphics.Limits{})
	s := NewSession(scene)
	mustSend(t, s, "a=t,i=1,f=32,s=1,v=1", rgba(1))
	for i := range 500 {
		mustSend(t, s, fmt.Sprintf("a=p,i=1,p=%d", i+1), "")
	}
	expire := func(id uint64) {
		placement, _ := s.Placement(1, id)
		if err := scene.MovePlacement(placement, graphics.PixelRect{Y: -100, Width: 1, Height: 1}); err != nil {
			t.Fatal(err)
		}
		if err := s.ScrollPlacements(-1, -50); err != nil {
			t.Fatal(err)
		}
	}
	expire(1)
	if len(s.placementKeys) != 499 {
		t.Fatalf("%d keys", len(s.placementKeys))
	}
	for i := range 490 {
		mustSend(t, s, fmt.Sprintf("a=d,d=i,i=1,p=%d", i+2), "")
	}
	expire(500)
	if len(s.placementKeys) > 9 || len(s.placements) != 8 {
		t.Fatalf("%d keys for %d placements", len(s.placementKeys), len(s.placements))
	}
}

// d=a and an erase of the scrollback forget keys whose placement is gone.
func TestRemovingPlacementsDropsStaleKeys(t *testing.T) {
	for name, remove := range map[string]func(*testing.T, *Session){
		"d=a": func(t *testing.T, s *Session) { mustSend(t, s, "a=d", "") },
		"erase scrollback": func(t *testing.T, s *Session) {
			if err := s.DeleteScrollbackPlacements(); err != nil {
				t.Fatal(err)
			}
		},
	} {
		t.Run(name, func(t *testing.T) {
			scene := graphics.NewScene(graphics.Limits{})
			s := NewSession(scene)
			mustSend(t, s, "a=T,i=1,p=1,f=32,s=1,v=1", rgba(1))
			id, _ := s.Placement(1, 1)
			if err := scene.RemovePlacement(id); err != nil {
				t.Fatal(err)
			}
			remove(t, s)
			if len(s.placements) != 0 {
				t.Fatalf("keys = %v", s.placements)
			}
		})
	}
}
