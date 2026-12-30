package ui

// Track applies to d the mouse gesture of this frame on the texts of rows:
// a press by character, word or row (1, 2 or 3 clicks), Shift+press to extend
// the selection, a drag that scrolls the list past its edges, and the release.
// src gives the text of each row, whose pieces are marked with TextOffset.
// Call it every frame, before the rows are built.
func (d *TextDrag) Track(rows Rows, src TextSource) {
	ev := rows.Press()
	if !ev.Pressed() && !d.active {
		return
	}
	x, y := ev.Pointer()
	hit, ok := rows.TextAt(x, y)
	ok = ok && hit.Row >= 0
	switch {
	case ev.Pressed():
		if !ok {
			return
		}
		if ev.Modifiers()&ModShift != 0 && d.has {
			d.Extend(src, d.anchor, d.pos(hit))
		} else {
			clicks := max(1, ev.Clicks())
			d.unit = TextUnit(min(clicks, 3) - 1) // known before pos
			d.Press(src, d.pos(hit), clicks)
		}
	case (ev.Dragging() || ev.DragEnded()) && ok: // the last motion can come with the release
		d.Move(src, d.pos(hit))
	}
	switch {
	case ev.Dragging():
		rows.DragScroll(y)
	case !ev.Held(): // released, or the release was lost
		d.Release()
	}
}

// pos is where hit puts an end of the selection: the nearest caret between
// characters, or the character under the pointer for larger units and Cells.
func (d *TextDrag) pos(hit TextHit) TextPos {
	if d.unit == TextChar && !d.Cells {
		return TextPos{hit.Row, hit.Caret}
	}
	return TextPos{hit.Row, hit.Cell}
}
