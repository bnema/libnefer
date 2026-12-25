package graphics

import (
	"errors"
	"math"
	"runtime"
	"slices"
	"strings"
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
	// Deferred, so that a failure stops the reader too.
	defer wait.Wait()
	defer close(done)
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

}

func placements(t *testing.T, scene *Scene, asset AssetID, n int, y int64) []PlacementID {
	t.Helper()
	operations := make([]Operation, n)
	for i := range operations {
		operations[i] = Operation{Kind: OperationPlace, Placement: PlacementSpec{Asset: asset, Destination: PixelRect{Y: y, Width: 4, Height: 4}}}
	}
	if err := scene.Apply(operations...); err != nil {
		t.Fatal(err)
	}
	var ids []PlacementID
	for _, placement := range scene.Snapshot().Placements() {
		if placement.Destination().Y == y && placement.AssetID() == asset {
			ids = append(ids, placement.ID())
		}
	}
	return ids
}

func allocatedBytes(runs int, f func()) uint64 {
	defer runtime.GOMAXPROCS(runtime.GOMAXPROCS(1))
	var before, after runtime.MemStats
	f()
	runtime.ReadMemStats(&before)
	for range runs {
		f()
	}
	runtime.ReadMemStats(&after)
	return (after.TotalAlloc - before.TotalAlloc) / uint64(runs)
}

// A write costs what the scene holds, not what it once held.
func TestWriteCostFollowsLivePlacements(t *testing.T) {
	scene, asset, kept := newPlacedScene(t)
	var operations []Operation
	for _, id := range placements(t, scene, asset, 8000, 10) {
		operations = append(operations, Operation{Kind: OperationRemovePlacement, PlacementID: id})
	}
	if err := scene.Apply(operations...); err != nil {
		t.Fatal(err)
	}
	got := allocatedBytes(20, func() {
		if err := scene.MovePlacement(kept, PixelRect{Width: 4, Height: 4}); err != nil {
			t.Fatal(err)
		}
	})
	if got > 8<<10 {
		t.Fatalf("%d bytes per write after a peak of 8000 placements", got)
	}
}

// Expired records do not outnumber the others, so reads and memory follow them.
func TestScrollCompactsExpiredPlacements(t *testing.T) {
	scene, asset, _ := newPlacedScene(t)
	placements(t, scene, asset, 1000, 10)
	placements(t, scene, asset, 10, 1000)
	mustScroll(t, scene, -20, 0)
	if live, held := scene.Usage().Placements, len(scene.state.placements); live != 10 || held != 10 || len(scene.state.index.entries) != 10 {
		t.Fatalf("live %d, records %d, entries %d", live, held, len(scene.state.index.entries))
	}
}

// Adding an asset shares the placements, whatever their number.
func TestAddAssetDoesNotCopyPlacements(t *testing.T) {
	cost := func(n int) uint64 {
		scene, asset, _ := newPlacedScene(t)
		placements(t, scene, asset, n, 10)
		return allocatedBytes(20, func() {
			id, err := scene.AddAsset(AssetBlob{Width: 1, Height: 1})
			if err != nil {
				t.Fatal(err)
			}
			if err := scene.RemoveAsset(id); err != nil {
				t.Fatal(err)
			}
		})
	}
	if few, many := cost(10), cost(5000); many > few+1<<10 {
		t.Fatalf("%d bytes with 10 placements, %d with 5000", few, many)
	}
}

// Placing and removing keep the index, and it still releases each asset with its
// last placement.
func TestScrollIndexFollowsPlaceAndRemove(t *testing.T) {
	scene, first, id := newPlacedScene(t) // bottom 4
	second, err := scene.AddAsset(AssetBlob{Width: 4, Height: 4})
	if err != nil {
		t.Fatal(err)
	}
	mustScroll(t, scene, -1, math.MinInt64)
	place := func(asset AssetID, y int64) PlacementID {
		placed, err := scene.PlaceAsset(asset, PixelRect{Y: y, Width: 4, Height: 4})
		if err != nil {
			t.Fatal(err)
		}
		if scene.state.index == nil {
			t.Fatal("place dropped the index")
		}
		return placed
	}
	low := place(second, 30)
	high := place(second, 10)
	last := place(first, 20)
	if err := scene.ApplyOperations([]Operation{{Kind: OperationRemovePlacement, PlacementID: low}}); err != nil {
		t.Fatal(err)
	}
	if scene.state.index == nil {
		t.Fatal("removal dropped the index")
	}
	for _, step := range []struct {
		floor    int64
		removed  PlacementID
		released []AssetID
	}{
		{3, id, nil},
		{13, high, []AssetID{second}},
		{23, last, []AssetID{first}},
	} {
		removed, released, err := scene.ScrollPlacements(-1, step.floor-1)
		for err == nil && removed == nil {
			removed, released, err = scene.ScrollPlacements(-1, step.floor-1)
		}
		if err != nil || !slices.Equal(removed, []PlacementID{step.removed}) || !slices.Equal(released, step.released) {
			t.Fatalf("removed %v released %v, %v", removed, released, err)
		}
	}
}

// A scroll is one generation, whatever it removes and releases.
func TestScrollPlacementsAdvancesGenerationOnce(t *testing.T) {
	scene, asset, _ := newPlacedScene(t)
	placements(t, scene, asset, 3, 100)
	for _, floor := range []int64{math.MinInt64, 10, 200} {
		before := scene.Generation()
		mustScroll(t, scene, -1, floor)
		if got := scene.Generation(); got != before+1 {
			t.Fatalf("floor %d: generation %d -> %d", floor, before, got)
		}
	}
	if scene.Usage() != (Usage{}) {
		t.Fatalf("usage = %+v", scene.Usage())
	}
}

// A run of asset removals fails on the operation which would fail alone, and
// changes nothing.
func TestApplyRemoveAssetRun(t *testing.T) {
	scene, used, _ := newPlacedScene(t)
	unused, err := scene.AddAsset(AssetBlob{Width: 1, Height: 1})
	if err != nil {
		t.Fatal(err)
	}
	remove := func(ids ...AssetID) error {
		operations := make([]Operation, len(ids))
		for i, id := range ids {
			operations[i] = Operation{Kind: OperationRemoveAsset, Asset: id}
		}
		return scene.Apply(operations...)
	}
	for _, tt := range []struct {
		ids  []AssetID
		want error
		text string
	}{
		{[]AssetID{unused, used, {99}}, ErrAssetInUse, "apply operation 1:"},
		{[]AssetID{unused, {99}, used}, ErrAssetNotFound, "apply operation 1:"},
		{[]AssetID{unused, unused}, ErrAssetNotFound, "apply operation 1:"},
	} {
		generation := scene.Generation()
		err := remove(tt.ids...)
		if !errors.Is(err, tt.want) || !strings.HasPrefix(err.Error(), tt.text) || scene.Generation() != generation || scene.Usage().Assets != 2 {
			t.Errorf("%v: %v", tt.ids, err)
		}
	}
	generation := scene.Generation()
	if err := remove(unused); err != nil || scene.Generation() != generation+1 || scene.Usage().Assets != 1 {
		t.Fatalf("remove: %v", err)
	}
}
