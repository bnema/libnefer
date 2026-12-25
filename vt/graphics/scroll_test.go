package graphics

import (
	"errors"
	"math"
	"slices"
	"sync"
	"testing"
)

func placementY(snapshot *Snapshot, id PlacementID) int64 {
	placement, _ := snapshot.Placement(id)
	return placement.Destination().Y
}

func mustScroll(t *testing.T, scene *Scene, dy, floor int64) []PlacementID {
	t.Helper()
	removed, _, err := scene.ScrollPlacements(dy, floor)
	if err != nil {
		t.Fatal(err)
	}
	return removed
}

func TestScrollPlacements(t *testing.T) {
	scene, asset, first := newPlacedScene(t)
	second, err := scene.PlaceAsset(asset, PixelRect{Y: 10, Width: 4, Height: 4})
	if err != nil {
		t.Fatal(err)
	}
	before := scene.Snapshot()

	if reached := mustScroll(t, scene, -6, math.MinInt64); reached != nil {
		t.Fatalf("reached = %v", reached)
	}
	after := scene.Snapshot()
	if y1, y2 := placementY(after, first), placementY(after, second); y1 != -6 || y2 != 4 {
		t.Fatalf("positions = %d %d", y1, y2)
	}
	views := after.Placements()
	// Layer 0 comes before layer 2.
	if views[0].Destination().Y != 4 || views[0].Spec().Destination.Y != 4 || views[1].Destination().Y != -6 {
		t.Fatalf("views = %+v", views)
	}
	fragments := after.VisiblePixelFragments(PixelRect{Width: 100, Height: 100})
	if len(fragments) != 1 || fragments[0].Destination.Y != 4 {
		t.Fatalf("fragments = %+v", fragments)
	}
	if after.Generation() != before.Generation()+1 || after.Usage() != before.Usage() {
		t.Fatalf("generation %d -> %d, usage %+v", before.Generation(), after.Generation(), after.Usage())
	}
	if y1, y2 := placementY(before, first), placementY(before, second); y1 != 0 || y2 != 10 {
		t.Fatalf("earlier snapshot moved: %d %d", y1, y2)
	}

	// A write takes positions as they are now, and keeps the others.
	if err := scene.MovePlacement(first, PixelRect{Y: 1, Width: 4, Height: 4}); err != nil {
		t.Fatal(err)
	}
	mustScroll(t, scene, 2, math.MinInt64)
	if y1, y2 := placementY(scene.Snapshot(), first), placementY(scene.Snapshot(), second); y1 != 3 || y2 != 6 {
		t.Fatalf("after a write: %d %d", y1, y2)
	}
	if placementY(after, first) != -6 {
		t.Fatal("earlier snapshot moved")
	}

	// Bottoms are 7 and 10: the floor takes the first, then the second and with
	// it the asset.
	held := scene.Snapshot()
	removed, released, err := scene.ScrollPlacements(-1, 6)
	if err != nil || !slices.Equal(removed, []PlacementID{first}) || released != nil {
		t.Fatalf("removed = %v %v, %v", removed, released, err)
	}
	if _, ok := scene.Snapshot().Placement(first); ok || scene.Usage().Placements != 1 || len(scene.Snapshot().Placements()) != 1 {
		t.Fatal("removed placement is still seen")
	}
	if err := scene.MovePlacement(first, PixelRect{Width: 4, Height: 4}); !errors.Is(err, ErrPlacementNotFound) {
		t.Fatalf("move removed placement: %v", err)
	}
	removed, released, err = scene.ScrollPlacements(-1, 100)
	if err != nil || !slices.Equal(removed, []PlacementID{second}) || !slices.Equal(released, []AssetID{asset}) {
		t.Fatalf("removed = %v %v, %v", removed, released, err)
	}
	if scene.Usage() != (Usage{}) || scene.Snapshot().Placements() != nil {
		t.Fatalf("usage = %+v", scene.Usage())
	}
	if held.Usage().Placements != 2 || len(held.Placements()) != 2 || len(held.Assets()) != 1 {
		t.Fatal("earlier snapshot changed")
	}
}

// A placement which cannot move without leaving int64 stays where it is.
func TestScrollPlacementsDoesNotWrap(t *testing.T) {
	for _, tt := range []struct{ far, dy int64 }{
		{math.MaxInt64 - 5, 10},
		{math.MinInt64 + 5, -10},
	} {
		scene, asset, near := newPlacedScene(t)
		far, err := scene.PlaceAsset(asset, PixelRect{Y: tt.far, Width: 4, Height: 4})
		if err != nil {
			t.Fatal(err)
		}
		for range 3 {
			mustScroll(t, scene, tt.dy, math.MinInt64)
		}
		snapshot := scene.Snapshot()
		if y, stayed := placementY(snapshot, near), placementY(snapshot, far); y != 3*tt.dy || stayed != tt.far {
			t.Errorf("dy=%d: positions = %d %d", tt.dy, y, stayed)
		}
	}

	// The origin itself cannot wrap either.
	scene, _, id := newPlacedScene(t)
	mustScroll(t, scene, math.MinInt64, math.MinInt64)
	mustScroll(t, scene, -1, math.MinInt64)
	if y := placementY(scene.Snapshot(), id); y != math.MinInt64 {
		t.Errorf("y = %d", y)
	}
}

func TestScrollWithoutPlacementsDoesNothing(t *testing.T) {
	scene := NewScene(Limits{})
	mustScroll(t, scene, -1, 0)
	if scene.Generation() != 0 {
		t.Fatalf("generation = %d", scene.Generation())
	}
}

// Run with -race: readers keep what they took while the scene scrolls.
func TestScrollPlacementsWithConcurrentReader(t *testing.T) {
	scene, asset, _ := newPlacedScene(t)
	// Far enough down to stay, and to keep the asset.
	id, err := scene.PlaceAsset(asset, PixelRect{Y: 1000, Width: 4, Height: 4})
	if err != nil {
		t.Fatal(err)
	}
	var wait sync.WaitGroup
	done := make(chan struct{})
	wait.Go(func() {
		for {
			snapshot := scene.Snapshot()
			y := placementY(snapshot, id)
			for range 10 {
				if uint64(len(snapshot.Placements())) != snapshot.Usage().Placements || placementY(snapshot, id) != y {
					t.Error("snapshot changed")
					return
				}
			}
			select {
			case <-done:
				return
			default:
			}
		}
	})
	for i := range 500 {
		mustScroll(t, scene, -1, int64(i/2-200))
		if i%7 == 0 {
			if _, err := scene.PlaceAsset(asset, PixelRect{Width: 4, Height: 4}); err != nil {
				t.Fatal(err)
			}
		}
	}
	close(done)
	wait.Wait()
}
