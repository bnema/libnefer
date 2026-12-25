package kittygraphics

import (
	"fmt"
	"math"
	"math/rand/v2"
	"reflect"
	"testing"

	"bnema.dev/libnefer/vt/graphics"
)

// modelScroll is the simple form of Scene.ScrollPlacements: it moves every
// placement which can move, and lists those which reached the floor.
func modelScroll(t *testing.T, scene *graphics.Scene, dy, floor int64) []graphics.PlacementID {
	t.Helper()
	var operations []graphics.Operation
	var reached []graphics.PlacementID
	for _, placement := range scene.Snapshot().Placements() {
		destination := placement.Destination()
		if dy > 0 && destination.Y > math.MaxInt64-dy || dy < 0 && destination.Y < math.MinInt64-dy {
			continue
		}
		destination.Y += dy
		bottom, valid := destination.Bottom()
		if !valid {
			continue
		}
		if bottom <= floor {
			reached = append(reached, placement.ID())
			continue
		}
		spec := placement.Spec()
		spec.Destination = destination
		operations = append(operations, graphics.Operation{Kind: graphics.OperationUpdatePlacement, PlacementID: placement.ID(), Placement: spec})
	}
	if err := scene.ApplyOperations(operations); err != nil {
		t.Fatal(err)
	}
	return reached
}

// modelPrune removes those placements one by one, with the assets which lose
// their last one and what the session maps to either.
func modelPrune(t *testing.T, s *Session, scene *graphics.Scene, ids []graphics.PlacementID) {
	t.Helper()
	lost := map[graphics.AssetID]bool{}
	for _, id := range ids {
		placement, ok := scene.Snapshot().Placement(id)
		if !ok {
			t.Fatalf("no placement %s", id)
		}
		lost[placement.AssetID()] = true
		if err := scene.RemovePlacement(id); err != nil {
			t.Fatal(err)
		}
		for key, mapped := range s.placements {
			if mapped == id {
				delete(s.placements, key)
			}
		}
	}
	for _, placement := range scene.Snapshot().Placements() {
		delete(lost, placement.AssetID())
	}
	for asset := range lost {
		if err := scene.RemoveAsset(asset); err != nil {
			t.Fatal(err)
		}
	}
	s.forgetAssets(lost)
}

// The generation is left out: the model takes several where the scroll takes one.
type observed struct {
	usage      graphics.Usage
	placements []graphics.PlacementView
	assets     []graphics.AssetID
	images     map[uint64]graphics.AssetID
	numbers    map[uint64][]uint64
	keys       map[placementKey]graphics.PlacementID
	children   map[uint64]Child
}

func observe(s *Session, scene *graphics.Scene) observed {
	snapshot := scene.Snapshot()
	o := observed{usage: snapshot.Usage(), placements: snapshot.Placements(), images: s.images, numbers: s.imageNumbers, keys: s.placements, children: s.children}
	for _, asset := range snapshot.Assets() {
		o.assets = append(o.assets, asset.ID())
	}
	return o
}

// Random uploads, puts, deletes, erases and scrolls, under a budget small
// enough to evict, leave a session in the same state with both scrolls.
func TestScrollMatchesModel(t *testing.T) {
	for seed := range uint64(300) {
		r := rand.New(rand.NewPCG(seed, 1))
		limits := graphics.Limits{MaxAssets: 6, MaxPlacements: 12}
		scenes := [2]*graphics.Scene{graphics.NewScene(limits), graphics.NewScene(limits)}
		sessions := [2]*Session{NewSession(scenes[0]), NewSession(scenes[1])}
		held := scenes[0].Snapshot()
		heldPlacements := held.Placements()
		for step := range 300 {
			id, p := 1+r.IntN(7), 1+r.IntN(3)
			var header, payload string
			var dy, floor int64
			move := int64(-1)
			switch r.IntN(13) {
			case 0:
				header, payload = fmt.Sprintf("a=T,i=%d,f=32,s=1,v=1,c=1,r=%d,z=%d", id, 1+r.IntN(4), r.IntN(3)), rgba(1)
			case 1:
				header, payload = "a=T,f=32,s=1,v=1", rgba(1)
			case 2:
				header, payload = fmt.Sprintf("a=t,i=%d,f=32,s=1,v=1", id), rgba(1)
			case 3:
				header = fmt.Sprintf("a=p,i=%d,p=%d,z=%d", id, p, r.IntN(3))
			case 4:
				header = fmt.Sprintf("a=d,d=%s,i=%d", []string{"a", "A", "i", "I"}[r.IntN(4)], id)
			case 5:
				header = "erase scrollback"
			case 7:
				header, payload = fmt.Sprintf("a=T,I=%d,f=32,s=1,v=1", id), rgba(1)
			case 6:
				// Far out, where a scroll cannot move it.
				move = []int64{math.MaxInt64 - 3, math.MinInt64 + 3, -40, 40}[r.IntN(4)]
			default:
				dy, floor = int64(r.IntN(9)-6), math.MinInt64
				if dy < 0 && r.IntN(4) != 0 {
					floor = int64(-r.IntN(30))
				}
			}
			for i, s := range sessions {
				switch {
				case dy != 0 && i == 0:
					if err := s.ScrollPlacements(dy, floor); err != nil {
						t.Fatal(err)
					}
				case dy != 0:
					modelPrune(t, s, scenes[i], modelScroll(t, scenes[i], dy, floor))
				case header == "erase scrollback":
					if err := s.DeleteScrollbackPlacements(); err != nil {
						t.Fatal(err)
					}
				case header != "":
					_, _ = s.Feed(apc(header+",q=2", payload))
				case move != -1:
					if views := scenes[i].Snapshot().Placements(); len(views) != 0 {
						destination := views[0].Destination()
						destination.Y = move
						if destination.Valid() {
							if err := scenes[i].MovePlacement(views[0].ID(), destination); err != nil {
								t.Fatal(err)
							}
						}
					}
				}
			}
			got, want := observe(sessions[0], scenes[0]), observe(sessions[1], scenes[1])
			if !reflect.DeepEqual(got, want) {
				t.Fatalf("seed %d step %d %q dy=%d floor=%d:\n got %+v\nwant %+v", seed, step, header, dy, floor, got, want)
			}
			if step%50 == 0 {
				if !reflect.DeepEqual(heldPlacements, held.Placements()) {
					t.Fatalf("seed %d step %d: snapshot changed", seed, step)
				}
				held = scenes[0].Snapshot()
				heldPlacements = held.Placements()
			}
		}
	}
}
