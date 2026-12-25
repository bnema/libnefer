package graphics

import (
	"cmp"
	"fmt"
	"maps"
	"math/bits"
	"slices"
	"sort"
	"sync"
)

type assetRecord struct {
	id      AssetID
	encoded []byte
	format  AssetFormat
	width   int64
	height  int64
	pixels  uint64
}

type placementRecord struct {
	id           PlacementID
	asset        AssetID
	source       PixelRect
	destination  PixelRect
	cells        CellRect
	explicitCols bool
	explicitRows bool
	layer        int64
	order        uint64
}

type sceneState struct {
	generation uint64
	nextAsset  uint64
	nextPlace  uint64
	nextOrder  uint64
	assets     map[AssetID]assetRecord
	placements map[PlacementID]placementRecord
	usage      Usage
	// ScrollPlacements shares both maps between states, so a stored placement is
	// not what a reader sees: originY is added to its Destination.Y, and one
	// whose stored bottom is at or above cut is gone. usage counts neither. A
	// write copies the maps and folds both back in.
	originY int64
	cut     int64 // minInt64 removes nothing, as no bottom is that low
	// index orders the placements by bottom, or is nil until a scroll needs it.
	// Its first expired entries are the ones cut removed.
	index   *scrollIndex
	expired int
}

// scrollIndex is immutable once built, and shared by states.
type scrollIndex struct {
	entries   []scrollEntry // by stored bottom
	minTop    int64
	maxBottom int64
}

type scrollEntry struct {
	bottom int64
	id     PlacementID
	asset  AssetID
	last   bool // no later entry shows the same asset
}

func (state *sceneState) live(record placementRecord) bool {
	return record.destination.Y+record.destination.Height > state.cut
}

func (state *sceneState) newScrollIndex() *scrollIndex {
	index := &scrollIndex{entries: make([]scrollEntry, 0, state.usage.Placements), minTop: maxInt64, maxBottom: minInt64}
	for id, record := range state.placements {
		if !state.live(record) {
			continue
		}
		bottom := record.destination.Y + record.destination.Height
		index.entries = append(index.entries, scrollEntry{bottom: bottom, id: id, asset: record.asset})
		index.minTop = min(index.minTop, record.destination.Y)
		index.maxBottom = max(index.maxBottom, bottom)
	}
	slices.SortFunc(index.entries, func(a, b scrollEntry) int {
		return cmp.Or(cmp.Compare(a.bottom, b.bottom), cmp.Compare(a.id.value, b.id.value))
	})
	seen := make(map[AssetID]bool)
	for i := len(index.entries) - 1; i >= 0; i-- {
		entry := &index.entries[i]
		entry.last = !seen[entry.asset]
		seen[entry.asset] = true
	}
	return index
}

// view returns the record with its position relative to the screen.
func (state *sceneState) view(record placementRecord) PlacementView {
	destination := record.destination
	destination.Y += state.originY
	return PlacementView{id: record.id, asset: record.asset, source: record.source, destination: destination, cells: record.cells, explicitCols: record.explicitCols, explicitRows: record.explicitRows, layer: record.layer}
}

// Scene owns a bounded set of immutable assets and sparse placements. Scene
// methods are safe for concurrent callers; snapshots never share mutable maps
// with the scene. The scene itself contains no text or renderer state.
type Scene struct {
	mu     sync.RWMutex
	limits Limits
	state  *sceneState
}

// NewScene creates an empty bounded graphics scene. Zero-valued limits use
// package defaults. Limits are copied and may be safely reused by the caller.
func NewScene(limits Limits) *Scene {
	return &Scene{limits: normalizeLimits(limits), state: emptyState()}
}

// New is a concise constructor alias.
func New(limits Limits) *Scene { return NewScene(limits) }

// NewSceneWithLimits is a descriptive constructor alias.
func NewSceneWithLimits(limits Limits) *Scene { return NewScene(limits) }

func emptyState() *sceneState {
	return &sceneState{
		nextAsset:  1,
		nextPlace:  1,
		nextOrder:  1,
		assets:     make(map[AssetID]assetRecord),
		placements: make(map[PlacementID]placementRecord),
		cut:        minInt64,
	}
}

func normalizeLimits(limits Limits) Limits {
	if limits.MaxAssets == 0 {
		limits.MaxAssets = DefaultMaxAssets
	}
	if limits.MaxPlacements == 0 {
		limits.MaxPlacements = DefaultMaxPlacements
	}
	if limits.MaxEncodedBytes == 0 {
		limits.MaxEncodedBytes = DefaultMaxEncodedBytes
	}
	if limits.MaxDecodedPixels == 0 {
		limits.MaxDecodedPixels = DefaultMaxDecodedPixels
	}
	if limits.MaxEncodedBytesPerAsset == 0 {
		limits.MaxEncodedBytesPerAsset = DefaultMaxEncodedBytesPerAsset
	}
	if limits.MaxDecodedPixelsPerAsset == 0 {
		limits.MaxDecodedPixelsPerAsset = DefaultMaxDecodedPixelsPerAsset
	}
	return limits
}

// Limits returns the immutable limits configured for the scene.
func (s *Scene) Limits() Limits {
	if s == nil {
		return Limits{}
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.limits
}

// AddAsset copies and registers an encoded asset, returning an opaque ID.
func (s *Scene) AddAsset(blob AssetBlob) (AssetID, error) {
	return s.addAsset(blob, true)
}

// AddAssetOwned is AddAsset for callers that hand over blob.Encoded: the scene
// keeps the slice without copying, so the caller must not read or modify it
// afterwards. Snapshots and AssetView still return copies. On error the scene
// does not retain blob.Encoded, so the caller keeps ownership of it.
func (s *Scene) AddAssetOwned(blob AssetBlob) (AssetID, error) {
	return s.addAsset(blob, false)
}

func (s *Scene) addAsset(blob AssetBlob, copyEncoded bool) (AssetID, error) {
	if s == nil {
		return AssetID{}, fmt.Errorf("add asset: %w", ErrInvalidAsset)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	candidate := cloneState(s.state)
	record, err := s.prepareAsset(blob, candidate, copyEncoded)
	if err != nil {
		return AssetID{}, err
	}
	id, ok := takeAssetID(candidate)
	if !ok {
		return AssetID{}, fmt.Errorf("add asset: %w", ErrIdentifierOverflow)
	}
	record.id = id
	candidate.assets[id] = record
	candidate.usage.Assets++
	candidate.usage.EncodedBytes += uint64(len(record.encoded))
	candidate.usage.DecodedPixels += record.pixels
	if err := advanceGeneration(candidate); err != nil {
		return AssetID{}, err
	}
	s.state = candidate
	return id, nil
}

// RegisterAsset is an alias for AddAsset.
func (s *Scene) RegisterAsset(blob AssetBlob) (AssetID, error) { return s.AddAsset(blob) }

// ReplaceAsset atomically replaces an asset while removing all placements that
// reference it. If validation or resource limits reject the new asset, the
// existing asset and placements remain unchanged.
func (s *Scene) ReplaceAsset(id AssetID, blob AssetBlob) (AssetID, error) {
	return s.replaceAsset(id, blob, true)
}

// ReplaceAssetOwned is ReplaceAsset for callers that hand over blob.Encoded;
// see AddAssetOwned. On error blob.Encoded is not retained.
func (s *Scene) ReplaceAssetOwned(id AssetID, blob AssetBlob) (AssetID, error) {
	return s.replaceAsset(id, blob, false)
}

func (s *Scene) replaceAsset(id AssetID, blob AssetBlob, copyEncoded bool) (AssetID, error) {
	if s == nil {
		return AssetID{}, fmt.Errorf("replace asset: %w", ErrAssetNotFound)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	candidate := cloneState(s.state)
	old, ok := candidate.assets[id]
	if !ok {
		return AssetID{}, fmt.Errorf("replace asset: %w", ErrAssetNotFound)
	}
	for placementID, placement := range candidate.placements {
		if placement.asset != id {
			continue
		}
		delete(candidate.placements, placementID)
		candidate.usage.Placements--
	}
	delete(candidate.assets, id)
	candidate.usage.Assets--
	candidate.usage.EncodedBytes -= uint64(len(old.encoded))
	candidate.usage.DecodedPixels -= old.pixels
	replacement, err := s.prepareAsset(blob, candidate, copyEncoded)
	if err != nil {
		return AssetID{}, err
	}
	replacementID, ok := takeAssetID(candidate)
	if !ok {
		return AssetID{}, fmt.Errorf("replace asset: %w", ErrIdentifierOverflow)
	}
	replacement.id = replacementID
	candidate.assets[replacementID] = replacement
	candidate.usage.Assets++
	candidate.usage.EncodedBytes += uint64(len(replacement.encoded))
	candidate.usage.DecodedPixels += replacement.pixels
	if err := advanceGeneration(candidate); err != nil {
		return AssetID{}, fmt.Errorf("replace asset: %w", err)
	}
	s.state = candidate
	return replacementID, nil
}

// AddEncodedAsset registers an asset from its encoded bytes and decoded pixel
// dimensions. The input bytes are copied before this method returns.
func (s *Scene) AddEncodedAsset(encoded []byte, width, height int64) (AssetID, error) {
	return s.AddAsset(AssetBlob{Encoded: encoded, Width: width, Height: height})
}

// RemoveAsset removes an unreferenced asset. Use RemoveAssetCascade when the
// asset's placements should be removed as one transaction.
func (s *Scene) RemoveAsset(id AssetID) error {
	if s == nil {
		return fmt.Errorf("remove asset: %w", ErrAssetNotFound)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	candidate := cloneState(s.state)
	if err := removeAsset(candidate, id, false); err != nil {
		return err
	}
	if err := advanceGeneration(candidate); err != nil {
		return fmt.Errorf("remove asset: %w", err)
	}
	s.state = candidate
	return nil
}

// RemoveAssetCascade removes an asset and all placements that reference it in
// one generation.
func (s *Scene) RemoveAssetCascade(id AssetID) error {
	if s == nil {
		return fmt.Errorf("remove asset: %w", ErrAssetNotFound)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	candidate := cloneState(s.state)
	if err := removeAsset(candidate, id, true); err != nil {
		return err
	}
	if err := advanceGeneration(candidate); err != nil {
		return fmt.Errorf("remove asset: %w", err)
	}
	s.state = candidate
	return nil
}

// Place adds one sparse placement and returns its opaque ID.
func (s *Scene) Place(spec PlacementSpec) (PlacementID, error) {
	if s == nil {
		return PlacementID{}, fmt.Errorf("place: %w", ErrInvalidPlacement)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	candidate := cloneState(s.state)
	record, err := s.preparePlacement(candidate, spec, nil)
	if err != nil {
		return PlacementID{}, err
	}
	if uint64(len(candidate.placements)) >= s.limits.MaxPlacements {
		return PlacementID{}, fmt.Errorf("place: %w", ErrTooManyPlacements)
	}
	id, ok := takePlacementID(candidate)
	if !ok {
		return PlacementID{}, fmt.Errorf("place: %w", ErrIdentifierOverflow)
	}
	record.id = id
	record.order = takeOrder(candidate)
	candidate.placements[id] = record
	candidate.usage.Placements++
	if err := advanceGeneration(candidate); err != nil {
		return PlacementID{}, fmt.Errorf("place: %w", err)
	}
	s.state = candidate
	return id, nil
}

// AddPlacement is an alias for Place.
func (s *Scene) AddPlacement(spec PlacementSpec) (PlacementID, error) { return s.Place(spec) }

// PlaceAsset creates a full-source placement of an asset.
func (s *Scene) PlaceAsset(asset AssetID, destination PixelRect) (PlacementID, error) {
	return s.Place(PlacementSpec{Asset: asset, Destination: destination})
}

// UpdatePlacement replaces the geometry and optional metadata of a placement.
// If spec.Asset and spec.AssetID are both invalid, the existing asset is kept.
func (s *Scene) UpdatePlacement(id PlacementID, spec PlacementSpec) error {
	if s == nil {
		return fmt.Errorf("update placement: %w", ErrPlacementNotFound)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	candidate := cloneState(s.state)
	existing, ok := candidate.placements[id]
	if !ok {
		return fmt.Errorf("update placement: %w", ErrPlacementNotFound)
	}
	record, err := s.preparePlacement(candidate, spec, &existing)
	if err != nil {
		return err
	}
	record.id = id
	record.order = existing.order
	candidate.placements[id] = record
	if err := advanceGeneration(candidate); err != nil {
		return fmt.Errorf("update placement: %w", err)
	}
	s.state = candidate
	return nil
}

// MovePlacement changes only the destination rectangle of a placement.
func (s *Scene) MovePlacement(id PlacementID, destination PixelRect) error {
	return s.UpdatePlacement(id, PlacementSpec{Destination: destination})
}

// RemovePlacement removes one sparse placement.
func (s *Scene) RemovePlacement(id PlacementID) error {
	if s == nil {
		return fmt.Errorf("remove placement: %w", ErrPlacementNotFound)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	candidate := cloneState(s.state)
	if _, ok := candidate.placements[id]; !ok {
		return fmt.Errorf("remove placement: %w", ErrPlacementNotFound)
	}
	delete(candidate.placements, id)
	candidate.usage.Placements--
	if err := advanceGeneration(candidate); err != nil {
		return fmt.Errorf("remove placement: %w", err)
	}
	s.state = candidate
	return nil
}

// Clear removes every asset and placement while preserving the monotonic ID
// counters. It publishes a new generation only when the scene is non-empty.
func (s *Scene) Clear() error {
	if s == nil {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.state.assets) == 0 && s.state.usage.Placements == 0 {
		return nil
	}
	candidate := cloneState(s.state)
	candidate.assets = make(map[AssetID]assetRecord)
	candidate.placements = make(map[PlacementID]placementRecord)
	candidate.usage = Usage{}
	if err := advanceGeneration(candidate); err != nil {
		return fmt.Errorf("clear scene: %w", err)
	}
	s.state = candidate
	return nil
}

// Apply commits sparse operations transactionally. If any operation fails,
// neither the state nor the generation changes.
func (s *Scene) Apply(operations ...Operation) error {
	if s == nil {
		return fmt.Errorf("apply operations: %w", ErrInvalidOperation)
	}
	if len(operations) == 0 {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	candidate := cloneState(s.state)
	for i, operation := range operations {
		if err := s.applyOperation(candidate, operation); err != nil {
			return fmt.Errorf("apply operation %d: %w", i, err)
		}
	}
	if err := advanceGeneration(candidate); err != nil {
		return fmt.Errorf("apply operations: %w", err)
	}
	s.state = candidate
	return nil
}

// ApplyOperations is the slice-taking form of Apply.
func (s *Scene) ApplyOperations(operations []Operation) error { return s.Apply(operations...) }

// ScrollPlacements moves every placement down by dy pixels, up when dy is
// negative. A placement whose moved edges would not fit in int64 stays where it
// is. Placements which moved and have their bottom at or above floor are removed,
// with each asset which loses its last placement that way; both are returned.
// math.MinInt64 removes nothing. The generation advances once if a placement
// remains, once if any is removed, and once per removed asset.
//
// The cost does not depend on the number of placements which stay, except on the
// first call after another change.
func (s *Scene) ScrollPlacements(dy, floor int64) (removed []PlacementID, released []AssetID, err error) {
	if s == nil {
		return nil, nil, fmt.Errorf("scroll placements: %w", ErrInvalidOperation)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if dy == 0 || s.state.usage.Placements == 0 {
		return nil, nil, nil
	}
	next := *s.state
	if next.index == nil {
		next.index = next.newScrollIndex()
		next.expired = 0
	}
	origin, ok := checkedAdd(next.originY, dy)
	if ok {
		_, topFits := checkedAdd(next.index.minTop, origin)
		_, bottomFits := checkedAdd(next.index.maxBottom, origin)
		ok = topFits && bottomFits
	}
	if !ok {
		return s.scrollEach(dy, floor)
	}
	next.originY = origin
	entries := next.index.entries
	for ; next.expired < len(entries) && entries[next.expired].bottom+origin <= floor; next.expired++ {
		entry := entries[next.expired]
		next.cut = entry.bottom
		removed = append(removed, entry.id)
		if entry.last {
			released = append(released, entry.asset)
		}
	}
	next.usage.Placements -= uint64(len(removed))
	if len(released) != 0 {
		next.assets = maps.Clone(next.assets)
	}
	if err := s.publishScroll(&next, next.usage.Placements != 0, removed, released); err != nil {
		return nil, nil, err
	}
	return removed, released, nil
}

// scrollEach is ScrollPlacements when some placement cannot move: it moves the
// others one by one. The caller holds the lock.
func (s *Scene) scrollEach(dy, floor int64) (removed []PlacementID, released []AssetID, err error) {
	next := cloneState(s.state)
	moved := false
	lost := make(map[AssetID]bool)
	for id, record := range next.placements {
		y, ok := checkedAdd(record.destination.Y, dy)
		if !ok {
			continue
		}
		bottom, ok := checkedEdge(y, record.destination.Height)
		if !ok {
			continue
		}
		if bottom <= floor {
			delete(next.placements, id)
			removed = append(removed, id)
			lost[record.asset] = true
			continue
		}
		record.destination.Y = y
		next.placements[id] = record
		moved = true
	}
	if !moved && len(removed) == 0 {
		return nil, nil, nil
	}
	next.usage.Placements -= uint64(len(removed))
	for _, record := range next.placements {
		delete(lost, record.asset)
	}
	for asset := range lost {
		released = append(released, asset)
	}
	if err := s.publishScroll(next, moved, removed, released); err != nil {
		return nil, nil, err
	}
	return removed, released, nil
}

// publishScroll releases the assets of a scrolled state, whose asset map it may
// write, and publishes it.
func (s *Scene) publishScroll(next *sceneState, moved bool, removed []PlacementID, released []AssetID) error {
	for _, id := range released {
		record := next.assets[id]
		delete(next.assets, id)
		next.usage.Assets--
		next.usage.EncodedBytes -= uint64(len(record.encoded))
		next.usage.DecodedPixels -= record.pixels
	}
	steps := uint64(len(released))
	if moved {
		steps++
	}
	if len(removed) != 0 {
		steps++
	}
	generation := next.generation
	if generation > ^uint64(0)-steps {
		return fmt.Errorf("scroll placements: %w", ErrGenerationOverflow)
	}
	next.generation = generation + steps
	s.state = next
	return nil
}

// Snapshot returns an immutable reference to the current scene state. Future
// scene mutations use copy-on-write maps and cannot alter this snapshot.
func (s *Scene) Snapshot() *Snapshot {
	if s == nil {
		return &Snapshot{state: emptyState()}
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	return &Snapshot{state: s.state}
}

// Generation returns the current scene generation.
func (s *Scene) Generation() Generation {
	if s == nil {
		return 0
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.state.generation
}

// Usage returns the current live resource usage.
func (s *Scene) Usage() Usage {
	if s == nil {
		return Usage{}
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.state.usage
}

func (s *Scene) prepareAsset(blob AssetBlob, state *sceneState, copyEncoded bool) (assetRecord, error) {
	data := blob.Encoded
	if blob.Width <= 0 || blob.Height <= 0 {
		return assetRecord{}, fmt.Errorf("add asset: %w", ErrInvalidAsset)
	}
	pixels, ok := decodedPixels(blob.Width, blob.Height, blob.DecodedPixels)
	if !ok {
		return assetRecord{}, fmt.Errorf("add asset: %w", ErrInvalidAsset)
	}
	encoded := uint64(len(data))
	if encoded > s.limits.MaxEncodedBytesPerAsset {
		return assetRecord{}, fmt.Errorf("add asset: %w", ErrEncodedBudget)
	}
	if pixels > s.limits.MaxDecodedPixelsPerAsset {
		return assetRecord{}, fmt.Errorf("add asset: %w", ErrDecodedPixelBudget)
	}
	if uint64(len(state.assets)) >= s.limits.MaxAssets {
		return assetRecord{}, fmt.Errorf("add asset: %w", ErrTooManyAssets)
	}
	if !within(state.usage.EncodedBytes, encoded, s.limits.MaxEncodedBytes) {
		return assetRecord{}, fmt.Errorf("add asset: %w", ErrEncodedBudget)
	}
	if !within(state.usage.DecodedPixels, pixels, s.limits.MaxDecodedPixels) {
		return assetRecord{}, fmt.Errorf("add asset: %w", ErrDecodedPixelBudget)
	}
	// Budgets count len(data). An owned slice with spare capacity would keep
	// unaccounted memory alive (for example base64 input padded with CR/LF
	// or a zlib read buffer), so it is trimmed by copying.
	if copyEncoded || cap(data)-len(data) > len(data)/8 {
		exact := make([]byte, len(data))
		copy(exact, data)
		data = exact
	}
	return assetRecord{encoded: data, format: blob.Format, width: blob.Width, height: blob.Height, pixels: pixels}, nil
}

func (s *Scene) preparePlacement(state *sceneState, spec PlacementSpec, existing *placementRecord) (placementRecord, error) {
	asset := spec.Asset
	if !asset.Valid() && existing != nil {
		asset = existing.asset
	}
	recordAsset, ok := state.assets[asset]
	if !ok {
		return placementRecord{}, fmt.Errorf("place: %w", ErrAssetNotFound)
	}
	destination := spec.Destination
	if existing != nil && destination == (PixelRect{}) {
		destination = existing.destination
	}
	if !destination.Valid() || destination.Empty() {
		return placementRecord{}, fmt.Errorf("place: %w", ErrInvalidPlacement)
	}
	source := spec.Source
	if source == (PixelRect{}) {
		if existing != nil && spec.Source == (PixelRect{}) {
			source = existing.source
		} else {
			source = PixelRect{Width: recordAsset.width, Height: recordAsset.height}
		}
	}
	if !source.Valid() || source.Empty() {
		return placementRecord{}, fmt.Errorf("place: %w", ErrInvalidPlacement)
	}
	assetBounds := PixelRect{Width: recordAsset.width, Height: recordAsset.height}
	if _, ok := assetBounds.Intersect(source); !ok || source != assetBounds && !containsRect(assetBounds, source) {
		return placementRecord{}, fmt.Errorf("place: %w", ErrInvalidPlacement)
	}
	cells := spec.Cells
	explicitCols, explicitRows := spec.ExplicitColumns, spec.ExplicitRows
	if existing != nil && !spec.HasCells && cells == (CellRect{}) {
		cells = existing.cells
		explicitCols, explicitRows = existing.explicitCols, existing.explicitRows
	}
	if cells != (CellRect{}) && (!cells.Valid() || cells.Empty()) {
		return placementRecord{}, fmt.Errorf("place: %w", ErrInvalidPlacement)
	}
	if cells == (CellRect{}) {
		explicitCols, explicitRows = false, false
	}
	layer := spec.Layer
	if existing != nil && !spec.HasLayer {
		layer = existing.layer
	}
	return placementRecord{asset: asset, source: source, destination: destination, cells: cells, explicitCols: explicitCols, explicitRows: explicitRows, layer: layer}, nil
}

func containsRect(outer, inner PixelRect) bool {
	right, okRight := outer.Right()
	innerRight, okInnerRight := inner.Right()
	bottom, okBottom := outer.Bottom()
	innerBottom, okInnerBottom := inner.Bottom()
	return okRight && okInnerRight && okBottom && okInnerBottom && inner.X >= outer.X && innerRight <= right && inner.Y >= outer.Y && innerBottom <= bottom
}

func removeAsset(state *sceneState, id AssetID, cascade bool) error {
	record, ok := state.assets[id]
	if !ok {
		return fmt.Errorf("remove asset: %w", ErrAssetNotFound)
	}
	for placementID, placement := range state.placements {
		if placement.asset != id {
			continue
		}
		if !cascade {
			return fmt.Errorf("remove asset %s: %w", id, ErrAssetInUse)
		}
		delete(state.placements, placementID)
		state.usage.Placements--
	}
	delete(state.assets, id)
	state.usage.Assets--
	state.usage.EncodedBytes -= uint64(len(record.encoded))
	state.usage.DecodedPixels -= record.pixels
	return nil
}

func (s *Scene) applyOperation(state *sceneState, operation Operation) error {
	switch operation.Kind {
	case OperationAddAsset:
		record, err := s.prepareAsset(operation.Blob, state, true)
		if err != nil {
			return err
		}
		id, ok := takeAssetID(state)
		if !ok {
			return fmt.Errorf("add asset: %w", ErrIdentifierOverflow)
		}
		record.id = id
		state.assets[id] = record
		state.usage.Assets++
		state.usage.EncodedBytes += uint64(len(record.encoded))
		state.usage.DecodedPixels += record.pixels
	case OperationRemoveAsset:
		if err := removeAsset(state, operation.Asset, false); err != nil {
			return err
		}
	case OperationPlace:
		record, err := s.preparePlacement(state, operation.Placement, nil)
		if err != nil {
			return err
		}
		if uint64(len(state.placements)) >= s.limits.MaxPlacements {
			return fmt.Errorf("place: %w", ErrTooManyPlacements)
		}
		id, ok := takePlacementID(state)
		if !ok {
			return fmt.Errorf("place: %w", ErrIdentifierOverflow)
		}
		record.id = id
		record.order = takeOrder(state)
		state.placements[id] = record
		state.usage.Placements++
	case OperationUpdatePlacement:
		existing, ok := state.placements[operation.PlacementID]
		if !ok {
			return fmt.Errorf("update placement: %w", ErrPlacementNotFound)
		}
		record, err := s.preparePlacement(state, operation.Placement, &existing)
		if err != nil {
			return err
		}
		record.id = existing.id
		record.order = existing.order
		state.placements[existing.id] = record
	case OperationRemovePlacement:
		if _, ok := state.placements[operation.PlacementID]; !ok {
			return fmt.Errorf("remove placement: %w", ErrPlacementNotFound)
		}
		delete(state.placements, operation.PlacementID)
		state.usage.Placements--
	default:
		return fmt.Errorf("operation kind %d: %w", operation.Kind, ErrInvalidOperation)
	}
	return nil
}

func cloneState(state *sceneState) *sceneState {
	if state == nil {
		return emptyState()
	}
	clone := *state
	clone.assets = maps.Clone(state.assets)
	clone.placements = maps.Clone(state.placements)
	if state.originY != 0 || state.cut != minInt64 {
		for id, record := range clone.placements {
			if !state.live(record) {
				delete(clone.placements, id)
				continue
			}
			record.destination.Y += state.originY
			clone.placements[id] = record
		}
	}
	clone.originY, clone.cut, clone.index, clone.expired = 0, minInt64, nil, 0
	return &clone
}

func advanceGeneration(state *sceneState) error {
	if state.generation == ^uint64(0) {
		return ErrGenerationOverflow
	}
	state.generation++
	return nil
}

func takeAssetID(state *sceneState) (AssetID, bool) {
	if state.nextAsset == 0 {
		return AssetID{}, false
	}
	id := AssetID{value: state.nextAsset}
	if state.nextAsset == ^uint64(0) {
		state.nextAsset = 0
	} else {
		state.nextAsset++
	}
	return id, true
}

func takePlacementID(state *sceneState) (PlacementID, bool) {
	if state.nextPlace == 0 {
		return PlacementID{}, false
	}
	id := PlacementID{value: state.nextPlace}
	if state.nextPlace == ^uint64(0) {
		state.nextPlace = 0
	} else {
		state.nextPlace++
	}
	return id, true
}

func takeOrder(state *sceneState) uint64 {
	order := state.nextOrder
	if state.nextOrder != ^uint64(0) {
		state.nextOrder++
	} else {
		state.nextOrder = 0
	}
	return order
}

func within(current, additional, limit uint64) bool {
	if current > limit {
		return false
	}
	return additional <= limit-current
}

func decodedPixels(width, height int64, declared uint64) (uint64, bool) {
	if width <= 0 || height <= 0 {
		return 0, false
	}
	w, h := uint64(width), uint64(height)
	if h != 0 && w > ^uint64(0)/h {
		return 0, false
	}
	computed := w * h
	// DecodedPixels is retained as an optional compatibility field, but it is
	// only a valid declaration when it agrees with the dimensions. Resource
	// accounting must never trust a caller-supplied number that can undercount
	// the pixels represented by the asset.
	if declared != 0 && declared != computed {
		return 0, false
	}
	return computed, true
}

// AssetView is an immutable view of a registered asset. Encoded returns a new
// byte slice on every call; no caller can mutate scene or snapshot storage.
type AssetView struct {
	id      AssetID
	encoded []byte
	format  AssetFormat
	width   int64
	height  int64
	pixels  uint64
}

// Asset is an alias for the immutable snapshot view.
type Asset = AssetView

func (a AssetView) ID() AssetID           { return a.id }
func (a AssetView) Format() AssetFormat   { return a.format }
func (a AssetView) Width() int64          { return a.width }
func (a AssetView) Height() int64         { return a.height }
func (a AssetView) DecodedPixels() uint64 { return a.pixels }
func (a AssetView) EncodedSize() uint64   { return uint64(len(a.encoded)) }
func (a AssetView) Encoded() []byte       { return append([]byte(nil), a.encoded...) }
func (a AssetView) Bytes() []byte         { return a.Encoded() }
func (a AssetView) Blob() AssetBlob {
	return AssetBlob{Encoded: a.Encoded(), Format: a.format, Width: a.width, Height: a.height, DecodedPixels: a.pixels}
}

// PlacementView is an immutable view of a sparse placement.
type PlacementView struct {
	id           PlacementID
	asset        AssetID
	source       PixelRect
	destination  PixelRect
	cells        CellRect
	explicitCols bool
	explicitRows bool
	layer        int64
}

// Placement is an alias for the immutable snapshot view.
type Placement = PlacementView

func (p PlacementView) ID() PlacementID        { return p.id }
func (p PlacementView) AssetID() AssetID       { return p.asset }
func (p PlacementView) Source() PixelRect      { return p.source }
func (p PlacementView) Destination() PixelRect { return p.destination }
func (p PlacementView) Cells() CellRect        { return p.cells }
func (p PlacementView) Layer() int64           { return p.layer }

// ExplicitColumns reports whether the client specified the column count;
// false means it was derived from the source aspect ratio or Cells is empty.
func (p PlacementView) ExplicitColumns() bool { return p.explicitCols }

// ExplicitRows reports whether the client specified the row count; false
// means it was derived from the source aspect ratio. Both flags are false
// when Cells is empty.
func (p PlacementView) ExplicitRows() bool { return p.explicitRows }

func (p PlacementView) Spec() PlacementSpec {
	return PlacementSpec{
		Asset:           p.asset,
		Source:          p.source,
		Destination:     p.destination,
		Cells:           p.cells,
		HasCells:        p.cells != (CellRect{}),
		ExplicitColumns: p.explicitCols,
		ExplicitRows:    p.explicitRows,
		Layer:           p.layer,
		HasLayer:        true,
	}
}

// Snapshot is an immutable reference to a scene state.
type Snapshot struct{ state *sceneState }

// Generation is a monotonically increasing scene generation.
func (s *Snapshot) Generation() uint64 {
	if s == nil || s.state == nil {
		return 0
	}
	return s.state.generation
}

// Usage reports the resources retained by this snapshot's state.
func (s *Snapshot) Usage() Usage {
	if s == nil || s.state == nil {
		return Usage{}
	}
	return s.state.usage
}

// Asset returns an immutable asset view by ID.
func (s *Snapshot) Asset(id AssetID) (AssetView, bool) {
	if s == nil || s.state == nil {
		return AssetView{}, false
	}
	record, ok := s.state.assets[id]
	if !ok {
		return AssetView{}, false
	}
	return AssetView(record), true
}

// GetAsset is an alias for Asset.
func (s *Snapshot) GetAsset(id AssetID) (AssetView, bool) { return s.Asset(id) }

// Assets returns immutable asset views in ID order.
func (s *Snapshot) Assets() []AssetView {
	if s == nil || s.state == nil || len(s.state.assets) == 0 {
		return nil
	}
	ids := make([]AssetID, 0, len(s.state.assets))
	for id := range s.state.assets {
		ids = append(ids, id)
	}
	sort.Slice(ids, func(i, j int) bool { return ids[i].value < ids[j].value })
	assets := make([]AssetView, 0, len(ids))
	for _, id := range ids {
		asset, _ := s.Asset(id)
		assets = append(assets, asset)
	}
	return assets
}

// Placement returns an immutable placement view by ID.
func (s *Snapshot) Placement(id PlacementID) (PlacementView, bool) {
	if s == nil || s.state == nil {
		return PlacementView{}, false
	}
	record, ok := s.state.placements[id]
	if !ok || !s.state.live(record) {
		return PlacementView{}, false
	}
	return s.state.view(record), true
}

// GetPlacement is an alias for Placement.
func (s *Snapshot) GetPlacement(id PlacementID) (PlacementView, bool) { return s.Placement(id) }

// Placements returns immutable placement views in layer and insertion order.
func (s *Snapshot) Placements() []PlacementView {
	if s == nil || s.state == nil || s.state.usage.Placements == 0 {
		return nil
	}
	placements := make([]placementRecord, 0, s.state.usage.Placements)
	for _, placement := range s.state.placements {
		if s.state.live(placement) {
			placements = append(placements, placement)
		}
	}
	sort.SliceStable(placements, func(i, j int) bool {
		if placements[i].layer != placements[j].layer {
			return placements[i].layer < placements[j].layer
		}
		return placements[i].order < placements[j].order
	})
	views := make([]PlacementView, 0, len(placements))
	for _, placement := range placements {
		views = append(views, s.state.view(placement))
	}
	return views
}

// VisibleFragments returns clipped placement fragments. viewport may be a
// PixelRect, CellRect, or Viewport. Unsupported or invalid viewport values
// produce no fragments rather than wrapping coordinates.
func (s *Snapshot) VisibleFragments(viewport any) []VisibleFragment {
	if s == nil || s.state == nil {
		return nil
	}
	pixels, cells, hasPixels, hasCells := viewportParts(viewport)
	if !hasPixels && !hasCells {
		return nil
	}
	placements := s.Placements()
	fragments := make([]VisibleFragment, 0, len(placements))
	for _, placement := range placements {
		visible, ok := visiblePlacement(placement, pixels, cells, hasPixels, hasCells)
		if ok {
			fragments = append(fragments, visible)
		}
	}
	return fragments
}

// VisiblePixelFragments is the typed pixel-space form of VisibleFragments.
func (s *Snapshot) VisiblePixelFragments(viewport PixelRect) []VisibleFragment {
	return s.VisibleFragments(viewport)
}

// VisibleCellFragments is the typed cell-space form of VisibleFragments.
func (s *Snapshot) VisibleCellFragments(viewport CellRect) []VisibleFragment {
	return s.VisibleFragments(viewport)
}

func viewportParts(viewport any) (PixelRect, CellRect, bool, bool) {
	switch value := viewport.(type) {
	case PixelRect:
		return value, CellRect{}, value.Valid() && !value.Empty(), false
	case CellRect:
		return PixelRect{}, value, false, value.Valid() && !value.Empty()
	case Viewport:
		hasPixels := value.Pixels != (PixelRect{})
		hasCells := value.Cells != (CellRect{})
		if hasPixels && (!value.Pixels.Valid() || value.Pixels.Empty()) {
			return PixelRect{}, CellRect{}, false, false
		}
		if hasCells && (!value.Cells.Valid() || value.Cells.Empty()) {
			return PixelRect{}, CellRect{}, false, false
		}
		return value.Pixels, value.Cells, hasPixels, hasCells
	case *Viewport:
		if value == nil {
			return PixelRect{}, CellRect{}, false, false
		}
		return viewportParts(*value)
	default:
		return PixelRect{}, CellRect{}, false, false
	}
}

func visiblePlacement(placement PlacementView, pixels PixelRect, cells CellRect, hasPixels, hasCells bool) (VisibleFragment, bool) {
	destination := placement.destination
	if hasPixels {
		var ok bool
		destination, ok = destination.Intersect(pixels)
		if !ok {
			return VisibleFragment{}, false
		}
	}
	var visibleCells CellRect
	if placement.cells.Valid() && !placement.cells.Empty() {
		visibleCells = placement.cells
		if hasCells {
			var ok bool
			visibleCells, ok = visibleCells.Intersect(cells)
			if !ok {
				return VisibleFragment{}, false
			}
			cellPixels, ok := mapSubRectCellToPixel(placement.cells, placement.destination, visibleCells)
			if !ok {
				return VisibleFragment{}, false
			}
			var pixelOK bool
			destination, pixelOK = destination.Intersect(cellPixels)
			if !pixelOK {
				return VisibleFragment{}, false
			}
		}
		if hasPixels {
			var ok bool
			visibleCells, ok = mapSubRectPixelToCell(placement.destination, placement.cells, destination)
			if !ok {
				return VisibleFragment{}, false
			}
			if hasCells {
				visibleCells, ok = visibleCells.Intersect(cells)
				if !ok {
					return VisibleFragment{}, false
				}
			}
		}
	} else if hasCells {
		return VisibleFragment{}, false
	}
	source, ok := mapSubRect(placement.destination, placement.source, destination)
	if !ok {
		return VisibleFragment{}, false
	}
	return VisibleFragment{PlacementID: placement.id, AssetID: placement.asset, Source: source, Destination: destination, Cells: visibleCells}, true
}

// mapSubRect maps a non-empty sub-rectangle from one rectangle's coordinate
// space into another rectangle's coordinate space. Its range mapping uses
// exact 128-bit arithmetic so products cannot wrap before division.
func mapSubRect(from, to, sub PixelRect) (PixelRect, bool) {
	if !from.Valid() || !to.Valid() || !sub.Valid() || from.Empty() || to.Empty() || sub.Empty() || !containsRect(from, sub) {
		return PixelRect{}, false
	}
	x, okX := mapRange(from.X, from.Width, to.X, to.Width, sub.X, mustRight(sub.X, sub.Width))
	y, okY := mapRange(from.Y, from.Height, to.Y, to.Height, sub.Y, mustRight(sub.Y, sub.Height))
	if !okX || !okY || x[1] <= x[0] || y[1] <= y[0] {
		return PixelRect{}, false
	}
	return PixelRect{X: x[0], Y: y[0], Width: x[1] - x[0], Height: y[1] - y[0]}, true
}

func mapSubRectCellToPixel(from CellRect, to PixelRect, sub CellRect) (PixelRect, bool) {
	if !from.Valid() || !to.Valid() || !sub.Valid() || from.Empty() || to.Empty() || sub.Empty() || !containsCellRect(from, sub) {
		return PixelRect{}, false
	}
	x, okX := mapRange(from.X, from.Width, to.X, to.Width, sub.X, mustRight(sub.X, sub.Width))
	y, okY := mapRange(from.Y, from.Height, to.Y, to.Height, sub.Y, mustRight(sub.Y, sub.Height))
	if !okX || !okY || x[1] <= x[0] || y[1] <= y[0] {
		return PixelRect{}, false
	}
	return PixelRect{X: x[0], Y: y[0], Width: x[1] - x[0], Height: y[1] - y[0]}, true
}

func mapSubRectPixelToCell(from PixelRect, to CellRect, sub PixelRect) (CellRect, bool) {
	if !from.Valid() || !to.Valid() || !sub.Valid() || from.Empty() || to.Empty() || sub.Empty() || !containsRect(from, sub) {
		return CellRect{}, false
	}
	x, okX := mapRange(from.X, from.Width, to.X, to.Width, sub.X, mustRight(sub.X, sub.Width))
	y, okY := mapRange(from.Y, from.Height, to.Y, to.Height, sub.Y, mustRight(sub.Y, sub.Height))
	if !okX || !okY || x[1] <= x[0] || y[1] <= y[0] {
		return CellRect{}, false
	}
	return CellRect{X: x[0], Y: y[0], Width: x[1] - x[0], Height: y[1] - y[0]}, true
}

func containsCellRect(outer, inner CellRect) bool {
	right, okRight := outer.Right()
	innerRight, okInnerRight := inner.Right()
	bottom, okBottom := outer.Bottom()
	innerBottom, okInnerBottom := inner.Bottom()
	return okRight && okInnerRight && okBottom && okInnerBottom && inner.X >= outer.X && innerRight <= right && inner.Y >= outer.Y && innerBottom <= bottom
}

func mustRight(start, width int64) int64 {
	right, _ := checkedEdge(start, width)
	return right
}

func mapRange(fromStart, fromSize, toStart, toSize, clipStart, clipEnd int64) ([2]int64, bool) {
	if fromSize <= 0 || toSize <= 0 || clipStart < fromStart || clipEnd < clipStart {
		return [2]int64{}, false
	}
	fromEnd, ok := checkedEdge(fromStart, fromSize)
	if !ok || clipEnd > fromEnd {
		return [2]int64{}, false
	}
	startOffset := clipStart - fromStart
	endOffset := clipEnd - fromStart
	startDelta, ok := ratio(startOffset, toSize, fromSize, false)
	if !ok {
		return [2]int64{}, false
	}
	endDelta, ok := ratio(endOffset, toSize, fromSize, true)
	if !ok {
		return [2]int64{}, false
	}
	start, ok := checkedAdd(toStart, startDelta)
	if !ok {
		return [2]int64{}, false
	}
	end, ok := checkedAdd(toStart, endDelta)
	if !ok || end <= start {
		return [2]int64{}, false
	}
	return [2]int64{start, end}, true
}

func ratio(offset, numerator, denominator int64, ceil bool) (int64, bool) {
	if offset < 0 || numerator <= 0 || denominator <= 0 {
		return 0, false
	}
	hi, lo := bits.Mul64(uint64(offset), uint64(numerator))
	divisor := uint64(denominator)
	// bits.Div64 requires hi < divisor. Otherwise the quotient cannot fit in
	// uint64 and consequently cannot fit in the int64 result type.
	if hi >= divisor {
		return 0, false
	}
	quotient, remainder := bits.Div64(hi, lo, divisor)
	if ceil && remainder != 0 {
		if quotient == ^uint64(0) {
			return 0, false
		}
		quotient++
	}
	if quotient > uint64(maxInt64) {
		return 0, false
	}
	return int64(quotient), true
}

func checkedAdd(a, b int64) (int64, bool) {
	if b > 0 && a > maxInt64-b {
		return 0, false
	}
	if b < 0 && a < minInt64-b {
		return 0, false
	}
	return a + b, true
}
