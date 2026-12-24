package vt

import renderer "bnema.dev/libnefer/vt/core"

// Resize changes the grid size. The primary screen reflows: a line too long for
// the new width wraps onto soft rows, growing joins them again, and rows leaving
// the top go to history. Blanks after the text never add a row, coloured or not.
//
// The active cursor stays on its character and its row never leaves the screen:
// blank rows at the bottom go first, then rows above the cursor go to history,
// then rows below it are dropped. History rows do not come back, and Kitty
// images are not repositioned. The alternate screen is cut, not reflowed: its
// program repaints it.
func (s *Screen) Resize(width, height int) {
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
		resize := func(b *buffer, row, col int, saved *cursorState, primary bool) (int, int, bool) {
			active := &bufferCursor{row: row, col: col}
			var savedPoint *bufferCursor
			if saved != nil && saved.saved {
				savedPoint = &bufferCursor{row: saved.row, col: saved.col}
			}
			var evicted [][]renderer.Cell
			var evictedBounds []LineBound
			var evictedIDs []RowID
			if primary {
				evicted, evictedBounds, evictedIDs = b.resize(width, height, active, savedPoint)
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
			s.Row, s.Col, _ = resize(s.buffer, s.Row, s.Col, &s.savedCursor, false)
			state.row, state.col, state.pendingWrap = resize(state.buffer, state.row, state.col, &state.savedCursor, true)
			state.scrollTop, state.scrollBottom = 0, height-1
		} else {
			var pending bool
			s.Row, s.Col, pending = resize(s.buffer, s.Row, s.Col, &s.savedCursor, true)
			if pending && !s.autoWrapMode {
				s.Col = width - 1
			}
		}
	}
	s.frame = s.buffer.frame
	s.geometry.Cols, s.geometry.Rows = width, height
	// A resize can split an in-flight escape sequence from the terminal state it
	// was meant to mutate; keep the durable child state but discard partial bytes.
	s.escapeBuf = s.escapeBuf[:0]
	s.kittyDiscard = false
	s.kittyDiscardEscaped = false
	s.abortAllKittyPending()
	s.resetScrollRegion()
	s.fullRedraw()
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
