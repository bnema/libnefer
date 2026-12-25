package graphics

import (
	"cmp"
	"fmt"
	"slices"
)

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
	slices.SortFunc(index.entries, compareEntries)
	seen := make(map[AssetID]bool)
	for i := len(index.entries) - 1; i >= 0; i-- {
		entry := &index.entries[i]
		entry.last = !seen[entry.asset]
		seen[entry.asset] = true
	}
	return index
}

// cloneForRemoval returns a state which may write both maps and delete from the
// placements, keeping the origin and the index. The caller then prunes it.
func cloneForRemoval(state *sceneState) *sceneState {
	next := *state
	next.copyAssets()
	if next.index == nil {
		next.copyPlacements()
		next.cut = minInt64
	} else {
		next.compact()
	}
	return &next
}

// prune drops the entries of the placements which are gone, from an index which
// no other state shares yet. minTop and maxBottom stay, as bounds.
func (index *scrollIndex) prune(placements map[PlacementID]placementRecord) {
	// Assets whose last entry went, until an earlier one takes its place.
	var lost map[AssetID]bool
	kept := len(index.entries)
	for i := len(index.entries) - 1; i >= 0; i-- {
		entry := index.entries[i]
		if _, ok := placements[entry.id]; !ok {
			if entry.last {
				if lost == nil {
					lost = make(map[AssetID]bool)
				}
				lost[entry.asset] = true
			}
			continue
		}
		if lost[entry.asset] {
			entry.last = true
			delete(lost, entry.asset)
		}
		kept--
		index.entries[kept] = entry
	}
	index.entries = index.entries[:copy(index.entries, index.entries[kept:])]
}

// add returns a state which also holds record, whose position is as seen. It
// keeps the origin and the index, so that the next scroll need not sort them
// again. The caller counts the record in usage.
func (state *sceneState) add(record placementRecord) *sceneState {
	stored := record
	y, ok := checkedAdd(record.destination.Y, -state.originY)
	if ok {
		stored.destination.Y = y
		_, ok = checkedEdge(y, stored.destination.Height)
	}
	if !ok || state.originY == minInt64 {
		next := cloneState(state)
		next.placements[record.id] = record
		return next
	}
	next := *state
	if next.index == nil {
		next.copyPlacements()
		next.cut = minInt64
	} else {
		next.compact()
		next.index.insert(stored)
	}
	next.placements[record.id] = stored
	return &next
}

// insert adds a new placement to an index which no other state shares yet.
func (index *scrollIndex) insert(record placementRecord) {
	entry := scrollEntry{bottom: record.destination.Y + record.destination.Height, id: record.id, asset: record.asset, last: true}
	// A new ID is above all others, so it goes after the entries of its bottom.
	at, _ := slices.BinarySearchFunc(index.entries, entry, compareEntries)
	for i := range index.entries {
		other := &index.entries[i]
		if other.asset != entry.asset || !other.last {
			continue
		}
		if i < at {
			other.last = false
		} else {
			entry.last = false
		}
		break
	}
	index.entries = slices.Insert(index.entries, at, entry)
	index.minTop = min(index.minTop, record.destination.Y)
	index.maxBottom = max(index.maxBottom, entry.bottom)
}

func compareEntries(a, b scrollEntry) int {
	return cmp.Or(cmp.Compare(a.bottom, b.bottom), cmp.Compare(a.id.value, b.id.value))
}

// compact drops the records which scrolls removed, from the map and from the
// index. The others keep their stored positions, so the index stays sorted.
func (state *sceneState) compact() {
	state.copyPlacements()
	index := *state.index
	// One more for add.
	index.entries = append(make([]scrollEntry, 0, len(index.entries)-state.expired+1), index.entries[state.expired:]...)
	state.index, state.expired, state.cut = &index, 0, minInt64
}

// ScrollPlacements moves every placement down by dy pixels, up when dy is
// negative. A placement whose moved edges would not fit in int64 stays where it
// is. Placements which moved and have their bottom at or above floor are removed,
// with each asset which loses its last placement that way; both are returned, in
// no particular order. math.MinInt64 removes nothing. A call which moves or
// removes a placement advances the generation once.
//
// It fails, changing nothing, with ErrInvalidOperation on a nil scene and
// ErrGenerationOverflow when the generation cannot advance.
//
// The cost does not grow with the number of placements which stay, except on the
// first call after a change other than Place or removals made by Apply.
// Removing placements is paid for over several calls, but releasing an asset
// copies the asset map.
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
		next.copyAssets()
	}
	// Once the removed records are no fewer than the others, so that reads and
	// memory follow what is left.
	if next.expired > 0 && next.expired >= len(entries)-next.expired {
		next.compact()
	}
	if err := s.publishScroll(&next, released); err != nil {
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
	next.shrink()
	if err := s.publishScroll(next, released); err != nil {
		return nil, nil, err
	}
	return removed, released, nil
}

// publishScroll releases the assets of a scrolled state, whose asset map it may
// write, and publishes it.
func (s *Scene) publishScroll(next *sceneState, released []AssetID) error {
	for _, id := range released {
		record := next.assets[id]
		delete(next.assets, id)
		next.usage.Assets--
		next.usage.EncodedBytes -= uint64(len(record.encoded))
		next.usage.DecodedPixels -= record.pixels
	}
	if err := advanceGeneration(next); err != nil {
		return fmt.Errorf("scroll placements: %w", err)
	}
	s.state = next
	return nil
}
