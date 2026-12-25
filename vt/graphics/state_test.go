package graphics

import (
	"maps"
	"math"
	"math/rand/v2"
	"slices"
	"testing"
)

type wanted struct {
	asset     AssetID
	y, height int64
}

// held is a snapshot with what it showed and stored when it was taken.
type held struct {
	snapshot *Snapshot
	views    []PlacementView
	assets   []AssetID
	records  map[PlacementID]placementRecord
	stored   map[AssetID]bool
	entries  []scrollEntry
	usage    Usage
}

func assetIDs(snapshot *Snapshot) []AssetID {
	var ids []AssetID
	for _, asset := range snapshot.Assets() {
		ids = append(ids, asset.ID())
	}
	return ids
}

func storedAssets(state *sceneState) map[AssetID]bool {
	ids := map[AssetID]bool{}
	for id := range state.assets {
		ids[id] = true
	}
	return ids
}

func hold(snapshot *Snapshot) held {
	h := held{snapshot: snapshot, views: snapshot.Placements(), assets: assetIDs(snapshot), records: maps.Clone(snapshot.state.placements), stored: storedAssets(snapshot.state), usage: snapshot.Usage()}
	if snapshot.state.index != nil {
		h.entries = slices.Clone(snapshot.state.index.entries)
	}
	return h
}

func (h held) check(t *testing.T, seed uint64, step int) {
	t.Helper()
	state := h.snapshot.state
	var entries []scrollEntry
	if state.index != nil {
		entries = state.index.entries
	}
	if !slices.Equal(h.views, h.snapshot.Placements()) || !slices.Equal(h.assets, assetIDs(h.snapshot)) || h.usage != h.snapshot.Usage() {
		t.Fatalf("seed %d step %d: an earlier snapshot reads differently", seed, step)
	}
	if !maps.Equal(h.records, state.placements) || !maps.Equal(h.stored, storedAssets(state)) || !slices.Equal(h.entries, entries) {
		t.Fatalf("seed %d step %d: what an earlier snapshot stores changed", seed, step)
	}
}

// Random writes and scrolls, positions near the int64 limits included, agree
// with a plain list of placements and leave earlier snapshots alone.
func TestSceneStatesAgainstModel(t *testing.T) {
	far := []int64{math.MaxInt64 - 20, math.MaxInt64 - 200, math.MinInt64 + 20, math.MinInt64 + 200}
	for seed := range uint64(300) {
		r := rand.New(rand.NewPCG(seed, 2))
		scene := NewScene(Limits{MaxAssets: 8, MaxPlacements: 40})
		model := map[PlacementID]wanted{}
		var assets []AssetID
		var snapshots []held
		position := func() int64 {
			if r.IntN(12) == 0 {
				return far[r.IntN(len(far))]
			}
			return int64(r.IntN(200) - 100)
		}
		someAsset := func() AssetID { return assets[r.IntN(len(assets))] }
		somePlacement := func() PlacementID {
			ids := slices.SortedFunc(maps.Keys(model), func(a, b PlacementID) int { return int(a.value) - int(b.value) })
			return ids[r.IntN(len(ids))]
		}
		drop := func(asset AssetID) {
			assets = slices.DeleteFunc(assets, func(id AssetID) bool { return id == asset })
			maps.DeleteFunc(model, func(_ PlacementID, w wanted) bool { return w.asset == asset })
		}
		shown := func(asset AssetID) bool {
			for _, w := range model {
				if w.asset == asset {
					return true
				}
			}
			return false
		}
		for step := range 300 {
			var err error
			switch op := r.IntN(14); {
			case len(assets) == 0 || op == 0 && len(assets) < 8:
				var id AssetID
				id, err = scene.AddAsset(AssetBlob{Width: 4, Height: 4})
				assets = append(assets, id)
			case op <= 3 && len(model) < 40:
				w := wanted{asset: someAsset(), y: position(), height: int64(1 + r.IntN(9))}
				var id PlacementID
				id, err = scene.PlaceAsset(w.asset, PixelRect{Y: w.y, Width: 4, Height: w.height})
				model[id] = w
			case op == 4 && len(model) != 0:
				id := somePlacement()
				w := model[id]
				w.y = position()
				err = scene.MovePlacement(id, PixelRect{Y: w.y, Width: 4, Height: w.height})
				model[id] = w
			case op == 5 && len(model) != 0:
				id := somePlacement()
				err = scene.RemovePlacement(id)
				delete(model, id)
			case op == 6 && len(model) != 0:
				var operations []Operation
				for range 1 + r.IntN(len(model)) {
					id := somePlacement()
					operations = append(operations, Operation{Kind: OperationRemovePlacement, PlacementID: id})
					delete(model, id)
				}
				err = scene.ApplyOperations(operations)
			case op == 7:
				asset := someAsset()
				if !shown(asset) {
					err = scene.RemoveAsset(asset)
					drop(asset)
				}
			case op == 8 && r.IntN(3) == 0:
				asset := someAsset()
				err = scene.RemoveAssetCascade(asset)
				drop(asset)
			case op == 9 && r.IntN(3) == 0:
				asset := someAsset()
				var id AssetID
				id, err = scene.ReplaceAsset(asset, AssetBlob{Width: 4, Height: 4})
				drop(asset)
				assets = append(assets, id)
			default:
				dy := int64(r.IntN(41) - 30)
				if r.IntN(30) == 0 {
					dy = []int64{150, -150, math.MaxInt64 / 2, math.MinInt64 / 2}[r.IntN(4)]
				}
				floor := int64(math.MinInt64)
				if r.IntN(3) != 0 {
					floor = int64(r.IntN(200) - 150)
				}
				var removed []PlacementID
				var released []AssetID
				removed, released, err = scene.ScrollPlacements(dy, floor)
				var wantRemoved []PlacementID
				lost := map[AssetID]bool{}
				for id, w := range model {
					y, ok := checkedAdd(w.y, dy)
					if !ok || dy == 0 {
						continue
					}
					bottom, ok := checkedEdge(y, w.height)
					if !ok {
						continue
					}
					w.y = y
					model[id] = w
					if bottom <= floor {
						wantRemoved = append(wantRemoved, id)
						lost[w.asset] = true
						delete(model, id)
					}
				}
				for asset := range lost {
					if shown(asset) {
						delete(lost, asset)
					}
				}
				byValue := func(a, b PlacementID) int { return int(a.value) - int(b.value) }
				slices.SortFunc(removed, byValue)
				slices.SortFunc(wantRemoved, byValue)
				if !slices.Equal(removed, wantRemoved) || len(released) != len(lost) {
					t.Fatalf("seed %d step %d: dy=%d floor=%d removed %v released %v, want %v %v", seed, step, dy, floor, removed, released, wantRemoved, lost)
				}
				for _, asset := range released {
					if !lost[asset] {
						t.Fatalf("seed %d step %d: released %v", seed, step, asset)
					}
					drop(asset)
				}
			}
			if err != nil {
				t.Fatalf("seed %d step %d: %v", seed, step, err)
			}
			snapshot := scene.Snapshot()
			got := map[PlacementID]wanted{}
			for _, p := range snapshot.Placements() {
				got[p.ID()] = wanted{asset: p.AssetID(), y: p.Destination().Y, height: p.Destination().Height}
			}
			if !maps.Equal(got, model) || snapshot.Usage().Placements != uint64(len(model)) || snapshot.Usage().Assets != uint64(len(assets)) {
				t.Fatalf("seed %d step %d: got %v, want %v", seed, step, got, model)
			}
			// What a state stores may differ from what it shows, but never by
			// wrapping around.
			for id, record := range snapshot.state.placements {
				if _, live := model[id]; live {
					if _, ok := checkedAdd(record.destination.Y, snapshot.state.originY); !ok {
						t.Fatalf("seed %d step %d: stored position of %v wraps", seed, step, id)
					}
				}
			}
			snapshots = append(snapshots, hold(snapshot))
			if len(snapshots) > 6 {
				snapshots[0].check(t, seed, step)
				snapshots = snapshots[1:]
			}
		}
		for _, h := range snapshots {
			h.check(t, seed, 300)
		}
	}
}

// compactMaps reports maps which hold no more room than sparse allows.
func compactMaps(t *testing.T, scene *Scene) {
	t.Helper()
	state := scene.state
	if sparse(len(state.placements), state.placementPeak) || sparse(len(state.assets), state.assetPeak) {
		t.Errorf("%d placements, peak %d; %d assets, peak %d", len(state.placements), state.placementPeak, len(state.assets), state.assetPeak)
	}
}

// Each removal makes its maps again once most entries are gone.
func TestRemovalsShrinkMaps(t *testing.T) {
	for name, remove := range map[string]func(*Scene, AssetID, []PlacementID) error{
		"apply": func(scene *Scene, _ AssetID, ids []PlacementID) error {
			operations := make([]Operation, len(ids))
			for i, id := range ids {
				operations[i] = Operation{Kind: OperationRemovePlacement, PlacementID: id}
			}
			return scene.ApplyOperations(operations)
		},
		"cascade": func(scene *Scene, asset AssetID, _ []PlacementID) error { return scene.RemoveAssetCascade(asset) },
		"replace": func(scene *Scene, asset AssetID, _ []PlacementID) error {
			_, err := scene.ReplaceAsset(asset, AssetBlob{Width: 1, Height: 1})
			return err
		},
		"one by one": func(scene *Scene, _ AssetID, ids []PlacementID) error {
			for _, id := range ids[:900] {
				if err := scene.RemovePlacement(id); err != nil {
					return err
				}
			}
			return nil
		},
	} {
		t.Run(name, func(t *testing.T) {
			scene, asset, _ := newPlacedScene(t)
			ids := placements(t, scene, asset, 1000, 10)
			if err := remove(scene, asset, ids); err != nil {
				t.Fatal(err)
			}
			compactMaps(t, scene)
		})
	}
}

// One Apply which adds and removes many records leaves no large map behind.
func TestApplyWhichAddsAndRemovesLeavesNoRoom(t *testing.T) {
	scene, asset, kept := newPlacedScene(t)
	var operations []Operation
	for i := range 8000 {
		operations = append(operations, Operation{Kind: OperationPlace, Placement: PlacementSpec{Asset: asset, Destination: PixelRect{Width: 1, Height: 1}}})
		operations = append(operations, Operation{Kind: OperationRemovePlacement, PlacementID: PlacementID{value: kept.value + uint64(i) + 1}})
	}
	// Removals after all the additions, so that the map grows first.
	slices.SortStableFunc(operations, func(a, b Operation) int { return int(a.Kind) - int(b.Kind) })
	for range 900 {
		operations = append(operations, Operation{Kind: OperationAddAsset, Blob: AssetBlob{Width: 1, Height: 1}})
	}
	for i := range 900 {
		operations = append(operations, Operation{Kind: OperationRemoveAsset, Asset: AssetID{value: asset.value + uint64(i) + 1}})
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
		t.Fatalf("%d bytes per write", got)
	}
}

// The quota counts the placements which are left, not the records still held.
func TestPlaceQuotaIgnoresExpiredRecords(t *testing.T) {
	scene := NewScene(Limits{MaxPlacements: 3})
	asset, err := scene.AddAsset(AssetBlob{Width: 4, Height: 4})
	if err != nil {
		t.Fatal(err)
	}
	for _, y := range []int64{0, 100, 200} {
		if _, err := scene.PlaceAsset(asset, PixelRect{Y: y, Width: 4, Height: 4}); err != nil {
			t.Fatal(err)
		}
	}
	mustScroll(t, scene, -10, 0)
	if len(scene.state.placements) != 3 || scene.Usage().Placements != 2 {
		t.Fatalf("%d records, %d placements", len(scene.state.placements), scene.Usage().Placements)
	}
	if _, err := scene.PlaceAsset(asset, PixelRect{Width: 4, Height: 4}); err != nil {
		t.Fatal(err)
	}
}
