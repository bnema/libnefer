package ui

// Track applies to d the mouse gesture of this frame on the texts of rows:
// a press by character, word or row (1, 2 or 3 clicks), Shift+press to extend
// the selection, a drag that scrolls the list past its edges, and the release.
// src gives the text of each row of the list, whose pieces are marked with
// TextOffset. Call it every frame, before the rows are built. A selection on
// rows that are gone is dropped; call Clear when the text of a row changes.
func (d *TextDrag) Track(rows Rows, src TextSource) {
	if d.has && max(d.anchor.Row, d.head.Row) >= rows.count {
		d.Clear()
	}
	ev := rows.Press()
	if !ev.Pressed() && !d.active {
		return
	}
	x, y := ev.Pointer()
	moved := ev.Dragging() || ev.DragEnded() // the last motion can come with the release
	if ev.Pressed() {
		d.Release() // of a gesture whose release was lost
		px, py := x, y
		if ev.Released() {
			px, py = ev.Origin() // another edge came in the same frame
		}
		hit, ok := rows.textRow(px, py)
		if !ok {
			return
		}
		clicks := max(1, ev.Clicks())
		if ev.Modifiers()&ModShift != 0 && d.has {
			// From the anchor as it was taken: its far end can be in the next word.
			d.Extend(src, d.anchorLo, d.pos(hit, d.unit))
		} else {
			d.Press(src, d.pos(hit, unitOfClicks(clicks)), clicks)
		}
		if ev.Held() { // a release in this frame ended the gesture before
			moved = ev.Dragging()
			x, y = rows.box.frame.state.x, rows.box.frame.state.y
		}
	}
	if moved {
		if hit, ok := rows.textRow(x, y); ok {
			d.Move(src, d.pos(hit, d.unit))
		}
	}
	switch {
	case ev.Dragging():
		rows.DragScroll(y)
	case !ev.Held(): // released, or the release was lost
		d.Release()
	}
}

// textRow is TextAt for a row that the list still has.
func (r Rows) textRow(x, y float64) (TextHit, bool) {
	hit, ok := r.TextAt(x, y)
	return hit, ok && hit.Row >= 0 && hit.Row < r.count
}

// pos is where hit puts an end of the selection: the nearest caret between
// characters, or the character under the pointer for larger units and Cells.
func (d *TextDrag) pos(hit TextHit, unit TextUnit) TextPos {
	if unit == TextChar && !d.Cells {
		return TextPos{hit.Row, hit.Caret}
	}
	return TextPos{hit.Row, hit.Cell}
}
