package graphics

import (
	"errors"
	"math"
	"testing"
)

func newPlacedScene(t *testing.T) (*Scene, AssetID, PlacementID) {
	t.Helper()
	scene := NewScene(Limits{})
	asset, err := scene.AddAsset(AssetBlob{Encoded: []byte{1, 2}, Width: 4, Height: 4})
	if err != nil {
		t.Fatal(err)
	}
	placement, err := scene.Place(PlacementSpec{
		Asset:       asset,
		Source:      PixelRect{X: 1, Y: 1, Width: 2, Height: 2},
		Destination: PixelRect{Width: 4, Height: 4},
		Layer:       2,
		HasLayer:    true,
	})
	if err != nil {
		t.Fatal(err)
	}
	return scene, asset, placement
}

// A rejected change leaves usage and generation as they were.
func TestSceneRejectsWithoutChange(t *testing.T) {
	full := PixelRect{Width: 4, Height: 4}
	for _, tt := range []struct {
		name string
		do   func(*Scene, AssetID, PlacementID) error
		want error
	}{
		{"asset without size", func(s *Scene, _ AssetID, _ PlacementID) error {
			_, err := s.AddAsset(AssetBlob{Width: 1})
			return err
		}, ErrInvalidAsset},
		{"asset pixel count overflows", func(s *Scene, _ AssetID, _ PlacementID) error {
			_, err := s.AddAsset(AssetBlob{Width: math.MaxInt64, Height: 3})
			return err
		}, ErrInvalidAsset},
		{"replace unknown asset", func(s *Scene, _ AssetID, _ PlacementID) error {
			_, err := s.ReplaceAsset(AssetID{99}, AssetBlob{Width: 1, Height: 1})
			return err
		}, ErrAssetNotFound},
		{"replace with invalid asset", func(s *Scene, a AssetID, _ PlacementID) error {
			_, err := s.ReplaceAsset(a, AssetBlob{})
			return err
		}, ErrInvalidAsset},
		{"remove unknown asset", func(s *Scene, _ AssetID, _ PlacementID) error { return s.RemoveAsset(AssetID{99}) }, ErrAssetNotFound},
		{"cascade unknown asset", func(s *Scene, _ AssetID, _ PlacementID) error { return s.RemoveAssetCascade(AssetID{99}) }, ErrAssetNotFound},
		{"place unknown asset", func(s *Scene, _ AssetID, _ PlacementID) error {
			_, err := s.PlaceAsset(AssetID{99}, full)
			return err
		}, ErrAssetNotFound},
		{"place without destination", func(s *Scene, a AssetID, _ PlacementID) error {
			_, err := s.PlaceAsset(a, PixelRect{})
			return err
		}, ErrInvalidPlacement},
		{"source past the asset", func(s *Scene, a AssetID, _ PlacementID) error {
			_, err := s.Place(PlacementSpec{Asset: a, Destination: full, Source: PixelRect{X: 3, Width: 2, Height: 1}})
			return err
		}, ErrInvalidPlacement},
		{"empty source", func(s *Scene, a AssetID, _ PlacementID) error {
			_, err := s.Place(PlacementSpec{Asset: a, Destination: full, Source: PixelRect{X: 1}})
			return err
		}, ErrInvalidPlacement},
		{"empty cells", func(s *Scene, a AssetID, _ PlacementID) error {
			_, err := s.Place(PlacementSpec{Asset: a, Destination: full, Cells: CellRect{Width: 1}})
			return err
		}, ErrInvalidPlacement},
		{"update unknown placement", func(s *Scene, _ AssetID, _ PlacementID) error { return s.MovePlacement(PlacementID{99}, full) }, ErrPlacementNotFound},
		{"update to invalid destination", func(s *Scene, _ AssetID, p PlacementID) error {
			return s.MovePlacement(p, PixelRect{Width: -1, Height: 1})
		}, ErrInvalidPlacement},
		{"remove unknown placement", func(s *Scene, _ AssetID, _ PlacementID) error { return s.RemovePlacement(PlacementID{99}) }, ErrPlacementNotFound},
		{"unknown operation", func(s *Scene, _ AssetID, p PlacementID) error {
			return s.Apply(Operation{Kind: OperationRemovePlacement, PlacementID: p}, Operation{})
		}, ErrInvalidOperation},
		{"operation on used asset", func(s *Scene, a AssetID, _ PlacementID) error {
			return s.Apply(Operation{Kind: OperationRemoveAsset, Asset: a})
		}, ErrAssetInUse},
		{"operation adds invalid asset", func(s *Scene, _ AssetID, _ PlacementID) error {
			return s.Apply(Operation{Kind: OperationAddAsset})
		}, ErrInvalidAsset},
		{"operation places unknown asset", func(s *Scene, _ AssetID, _ PlacementID) error {
			return s.Apply(Operation{Kind: OperationPlace})
		}, ErrAssetNotFound},
		{"operation updates unknown placement", func(s *Scene, _ AssetID, _ PlacementID) error {
			return s.Apply(Operation{Kind: OperationUpdatePlacement})
		}, ErrPlacementNotFound},
	} {
		t.Run(tt.name, func(t *testing.T) {
			scene, asset, placement := newPlacedScene(t)
			before := scene.Snapshot()
			if err := tt.do(scene, asset, placement); !errors.Is(err, tt.want) {
				t.Fatalf("error = %v, want %v", err, tt.want)
			}
			if scene.Generation() != before.Generation() || scene.Usage() != before.Usage() {
				t.Fatalf("scene changed: %#v", scene.Usage())
			}
		})
	}
}

func TestSceneTotalBudgets(t *testing.T) {
	for _, tt := range []struct {
		name   string
		limits Limits
		want   error
	}{
		{"encoded total", Limits{MaxEncodedBytes: 3}, ErrEncodedBudget},
		{"encoded per asset", Limits{MaxEncodedBytesPerAsset: 1}, ErrEncodedBudget},
		{"pixels total", Limits{MaxDecodedPixels: 7}, ErrDecodedPixelBudget},
		{"pixels per asset", Limits{MaxDecodedPixelsPerAsset: 3}, ErrDecodedPixelBudget},
	} {
		t.Run(tt.name, func(t *testing.T) {
			scene := NewScene(tt.limits)
			blob := AssetBlob{Encoded: []byte{1, 2}, Width: 2, Height: 2}
			var err error
			for range 2 {
				if _, err = scene.AddAsset(blob); err != nil {
					break
				}
			}
			if !errors.Is(err, tt.want) {
				t.Fatalf("error = %v, want %v", err, tt.want)
			}
			if got := scene.Usage(); got.EncodedBytes != 2*got.Assets || got.DecodedPixels != 4*got.Assets {
				t.Fatalf("usage = %#v", got)
			}
		})
	}
}

// Moving a placement, as scrolling does, keeps what it shows and its depth.
func TestMovePlacementKeepsSourceAndLayer(t *testing.T) {
	scene, _, id := newPlacedScene(t)
	to := PixelRect{Y: -20, Width: 4, Height: 4}
	if err := scene.MovePlacement(id, to); err != nil {
		t.Fatal(err)
	}
	got, _ := scene.Snapshot().Placement(id)
	if got.Destination() != to || got.Source() != (PixelRect{X: 1, Y: 1, Width: 2, Height: 2}) || got.Layer() != 2 {
		t.Fatalf("placement = %#v", got)
	}
}

func TestSceneRemovalAndReplacement(t *testing.T) {
	scene, asset, placement := newPlacedScene(t)
	before := scene.Snapshot()
	if err := scene.RemovePlacement(placement); err != nil {
		t.Fatal(err)
	}
	if err := scene.RemoveAsset(asset); err != nil {
		t.Fatal(err)
	}
	if scene.Usage() != (Usage{}) || before.Usage().Placements != 1 {
		t.Fatalf("usage = %#v, earlier snapshot = %#v", scene.Usage(), before.Usage())
	}

	scene, asset, _ = newPlacedScene(t)
	replaced, err := scene.ReplaceAsset(asset, AssetBlob{Encoded: []byte{9}, Width: 1, Height: 1})
	if err != nil {
		t.Fatal(err)
	}
	if got := scene.Usage(); replaced == asset || got != (Usage{Assets: 1, EncodedBytes: 1, DecodedPixels: 1}) {
		t.Fatalf("usage after replace = %#v", got)
	}

	if err := scene.Clear(); err != nil {
		t.Fatal(err)
	}
	cleared := scene.Generation()
	if err := scene.Clear(); err != nil {
		t.Fatal(err)
	}
	if scene.Usage() != (Usage{}) || scene.Generation() != cleared {
		t.Fatal("clearing an empty scene published a generation")
	}
	next, err := scene.AddAsset(AssetBlob{Width: 1, Height: 1})
	if err != nil || next == replaced || next == asset {
		t.Fatalf("id %v reused after clear (%v)", next, err)
	}
}
