package vt

import (
	"fmt"
	"slices"

	renderer "bnema.dev/libnefer/vt/core"
	"bnema.dev/libnefer/vt/graphics"
)

// Resize changes the grid size. The primary screen reflows: a line too long for
// the new width wraps onto soft rows, growing joins them again, and rows leaving
// the top go to history. Blanks after the text never add a row, coloured or not.
//
// The active cursor stays on its character and its row never leaves the screen:
// blank rows at the bottom go first, then rows above the cursor go to history,
// then rows below it are dropped. History rows do not come back. The alternate
// screen is cut, not reflowed: its program repaints it.
//
// A Kitty image whose top row is on the primary screen follows the start of that
// row through reflow, on the screen or into history, and keeps its column. If the
// end of its line is cut off, it stays on the last row kept. Images already in
// history, and those whose whole line is dropped, move up by the number of rows
// which go to history. Images are placed at the cell height in use before the
// call, are not rescaled, and are dropped past the history limit as when
// scrolling. Alternate screen images do not move.
func (s *Screen) Resize(width, height int) {
	_, cellHeight, _ := s.kittyCellPixels()
	s.resize(width, height, cellHeight)
}

// resize is Resize for images placed with cells cellHeight pixels high, zero when
// unknown. SetGeometry has already replaced the geometry which tells it.
func (s *Screen) resize(width, height, cellHeight int) {
	if width == s.frame.Width && height == s.frame.Height {
		s.geometry.Cols, s.geometry.Rows = width, height
		return
	}
	if width <= 0 || height <= 0 {
		// renderer.Frame permits a collapsed geometry. There is no layout to
		// preserve until a usable viewport is supplied again.
		width, height = max(width, 0), max(height, 0)
		s.buffer = s.newBuffer(width, height)
		s.Row, s.Col = 0, 0
		if state := s.alternate; state != nil {
			state.buffer = s.newBuffer(width, height)
			state.row, state.col = 0, 0
			state.scrollTop, state.scrollBottom = 0, height-1
		}
	} else {
		// resize lays out one screen state. Only the primary screen reflows: a
		// program on the alternate screen repaints it. pending reports a cursor
		// left after the last column, where the next character wraps; the
		// caller applies autowrap.
		resize := func(b *buffer, graphics *screenGraphicsState, row, col int, saved *cursorState, primary bool) (int, int, bool) {
			active := &bufferCursor{row: row, col: col}
			var savedPoint *bufferCursor
			if saved != nil && saved.saved {
				savedPoint = &bufferCursor{row: saved.row, col: saved.col}
			}
			var evicted [][]renderer.Cell
			var evictedBounds []LineBound
			var evictedIDs []RowID
			if primary {
				// Without reflow every row moves by the evicted count.
				var anchors []imageAnchor
				if graphics != nil && cellHeight > 0 && graphics.scene.Usage().Placements > 0 && b.needsReflow(width, active) {
					anchors = b.imageAnchors(graphics.scene, cellHeight)
				}
				evicted, evictedBounds, evictedIDs = b.resize(width, height, active, savedPoint)
				b.followImages(graphics, anchors, cellHeight, evictedBounds, evictedIDs)
			} else {
				evicted, evictedBounds, evictedIDs = b.resizeFixed(width, height, active, savedPoint, false)
			}
			for i := range evictedIDs {
				if evictedIDs[i] == 0 {
					evictedIDs[i] = s.nextRowIDValue()
				}
			}
			s.fillMissingRowIDs(b)
			if primary {
				// Before the rows are recorded: the history floor counts them as
				// still to be added.
				s.scrollEvictedGraphics(graphics, cellHeight, len(evicted))
				for i, line := range evicted {
					s.recordEvicted(line, evictedBounds[i], evictedIDs[i])
				}
			}
			if savedPoint != nil {
				saved.pendingWrap = primary && saved.autoWrapMode && savedPoint.col >= width
				saved.row, saved.col = savedPoint.row, clamp(savedPoint.col, 0, cursorMaxCol(width, saved.pendingWrap))
			}
			pending := primary && active.col >= width
			return active.row, clamp(active.col, 0, cursorMaxCol(width, pending)), pending
		}

		if state := s.alternate; state != nil {
			// Both screen states are laid out independently, but active and saved
			// cursors for each state are mapped by their single buffer layout pass.
			s.Row, s.Col, _ = resize(s.buffer, s.graphics, s.Row, s.Col, &s.savedCursor, false)
			state.row, state.col, state.pendingWrap = resize(state.buffer, state.graphics, state.row, state.col, &state.savedCursor, true)
			state.scrollTop, state.scrollBottom = 0, height-1
		} else {
			var pending bool
			s.Row, s.Col, pending = resize(s.buffer, s.graphics, s.Row, s.Col, &s.savedCursor, true)
			if pending && !s.autoWrapMode {
				s.Col = width - 1
			}
		}
	}
	s.frame = s.buffer.frame
	s.geometry.Cols, s.geometry.Rows = width, height
	// A resize can split an in-flight escape sequence from the terminal state it
	// was meant to mutate; keep the durable child state but discard partial bytes.
	s.dropEscape()
	s.abortAllKittyPending()
	s.resetScrollRegion()
	s.fullRedraw()
}

// imageAnchor is the text under the top row of an image: offset cells into the
// logical line whose first row is line.
type imageAnchor struct {
	placement   graphics.PlacementView
	line        RowID
	row, offset int
}

// imageAnchors returns the anchors of the placements whose top row is on b.
func (b *buffer) imageAnchors(scene *graphics.Scene, cellHeight int) []imageAnchor {
	var anchors []imageAnchor
	for _, placement := range scene.Snapshot().Placements() {
		y := placement.Destination().Y
		if y < 0 || y/int64(cellHeight) >= int64(b.frame.Height) {
			continue
		}
		anchor := imageAnchor{placement: placement, row: int(y / int64(cellHeight))}
		start := anchor.row
		for ; start > 0 && b.boundaries[start-1].Soft; start-- {
			anchor.offset += b.extent(start - 1)
		}
		anchor.line = b.rowIDs[start]
		anchors = append(anchors, anchor)
	}
	return anchors
}

// followImages moves each anchored image by the rows its text moved, counted from
// the old top of the screen: the caller then scrolls every image by the evicted
// rows. b holds the reflowed screen, below the evicted rows. An image whose line
// is not found, or has no row ID, is left to that scroll.
func (b *buffer) followImages(g *screenGraphicsState, anchors []imageAnchor, cellHeight int, evictedBounds []LineBound, evictedIDs []RowID) {
	if len(anchors) == 0 {
		return
	}
	bounds := slices.Concat(evictedBounds, b.boundaries)
	ids := slices.Concat(evictedIDs, b.rowIDs)
	var operations []graphics.Operation
	for _, anchor := range anchors {
		row := slices.Index(ids, anchor.line)
		if anchor.line == 0 || row < 0 {
			continue
		}
		for offset := anchor.offset; row+1 < len(bounds) && bounds[row].Soft && offset >= bounds[row].End; row++ {
			offset -= bounds[row].End
		}
		spec := anchor.placement.Spec()
		spec.Destination.Y += int64(row-anchor.row) * int64(cellHeight)
		if _, valid := spec.Destination.Bottom(); valid && row != anchor.row {
			operations = append(operations, graphics.Operation{Kind: graphics.OperationUpdatePlacement, PlacementID: anchor.placement.ID(), Placement: spec})
		}
	}
	if len(operations) != 0 {
		if err := g.scene.Apply(operations...); err != nil {
			panic(fmt.Errorf("reflow graphics placements: %w", err))
		}
	}
}

// cursorMaxCol is the rightmost cursor column: width itself only for a cursor
// waiting to wrap.
func cursorMaxCol(width int, pendingWrap bool) int {
	if pendingWrap {
		return width
	}
	return width - 1
}

func clamp(v, lo, hi int) int {
	if hi < lo {
		return lo
	}
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}
