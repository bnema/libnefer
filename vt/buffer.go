package vt

import renderer "bnema.dev/libnefer/vt/core"

// buffer owns the visible VT grid and the physical-row boundaries needed to
// reconstruct logical lines. History deliberately is not part of this type:
// reflow is bounded by the live grid.
type buffer struct {
	frame      renderer.Frame
	boundaries []LineBound
	rowIDs     []RowID
}

// LineBound describes a physical row's logical extent. End is exclusive: it is
// the count of meaningful cells, so the last significant column is End-1. It
// excludes padding introduced when a wide rune was moved off the right edge.
// Soft reports that the row continues into the following physical row.
type LineBound struct {
	End  int
	Soft bool
}

func newBuffer(width, height int) *buffer {
	return &buffer{frame: renderer.NewFrame(width, height), boundaries: make([]LineBound, height), rowIDs: make([]RowID, height)}
}

func (b *buffer) clone() *buffer {
	out := &buffer{
		frame:      b.frame.Clone(),
		boundaries: append([]LineBound(nil), b.boundaries...),
		rowIDs:     append([]RowID(nil), b.rowIDs...),
	}
	return out
}

func (b *buffer) content(y, end int) {
	if y < 0 || y >= len(b.boundaries) {
		return
	}
	b.boundaries[y].End = max(b.boundaries[y].End, clamp(end, 0, b.frame.Width))
}

// bound reports the logical extent of row y. Callers on eviction paths may run
// against a nil or shorter buffer than the frame they are walking, so an
// unknown row reads as a hard row of no extent rather than panicking.
func (b *buffer) bound(y int) LineBound {
	if b == nil || y < 0 || y >= len(b.boundaries) {
		return LineBound{}
	}
	return b.boundaries[y]
}

func (b *buffer) truncate(y, end int) {
	if y < 0 || y >= len(b.boundaries) {
		return
	}
	b.boundaries[y].End = min(b.boundaries[y].End, clamp(end, 0, b.frame.Width))
}

// insert retains the meaningful shifted tail when insertion happens within it.
func (b *buffer) insert(y, at, width int) {
	if y < 0 || y >= len(b.boundaries) || at >= b.boundaries[y].End {
		return
	}
	b.boundaries[y].End = min(b.boundaries[y].End+width, b.frame.Width)
}

func (b *buffer) hard(y int) {
	if y >= 0 && y < len(b.boundaries) {
		b.boundaries[y].Soft = false
	}
}

func (b *buffer) soft(y int) {
	if y >= 0 && y < len(b.boundaries) {
		b.boundaries[y].End = b.frame.Width
		b.boundaries[y].Soft = true
	}
}

func (b *buffer) continueRow(y int) {
	if y >= 0 && y < len(b.boundaries) {
		b.boundaries[y].Soft = true
	}
}

func (b *buffer) clear(y, x0, x1 int) {
	if y < 0 || y >= len(b.boundaries) {
		return
	}
	b.content(y, x1)
	if x1 >= b.frame.Width {
		// Erasing through the right edge leaves nothing flowing onto the next
		// row: the logical line ends here. Keeping a stale soft link would let
		// reflow merge a repainted row with the unrelated row below it.
		b.boundaries[y].Soft = false
	}
	if x0 == 0 && x1 >= b.frame.Width {
		b.boundaries[y] = LineBound{}
	}
}

func (b *buffer) scrollUp(top, bottom, n int) {
	// A region operation changes which rows meet at both region edges. A soft
	// boundary belongs to the row it follows, not the cells moved into its
	// neighbor, so sever links crossing either edge before reflow can observe
	// them.
	b.hard(top - 1)
	copy(b.boundaries[top:bottom-n+1], b.boundaries[top+n:bottom+1])
	copy(b.rowIDs[top:bottom-n+1], b.rowIDs[top+n:bottom+1])
	for y := bottom - n + 1; y <= bottom; y++ {
		b.boundaries[y] = LineBound{}
		b.rowIDs[y] = 0
	}
	b.hard(bottom - n)
}

func (b *buffer) scrollDown(top, bottom, n int) {
	// See scrollUp: the old top no longer follows the row above the region, and
	// the last moved row no longer precedes the row below it.
	b.hard(top - 1)
	copy(b.boundaries[top+n:bottom+1], b.boundaries[top:bottom-n+1])
	copy(b.rowIDs[top+n:bottom+1], b.rowIDs[top:bottom-n+1])
	for y := top; y < top+n; y++ {
		b.boundaries[y] = LineBound{}
		b.rowIDs[y] = 0
	}
	b.hard(bottom)
}

// isBlankGlyph reports whether cell shows no character. Its style is ignored.
func isBlankGlyph(cell renderer.Cell) bool {
	return (cell.Rune == ' ' || cell.Rune == 0) && !cell.Continuation && cell.Payload.Empty()
}

// textScanCells is the row width textEnd scans without allocating.
const textScanCells = 512

// textEnd is the exclusive column of the last character of row y, or zero when
// it has none. It reads runes only, which is all a Screen writes into a cell
// besides its style.
func (b *buffer) textEnd(y int) int {
	// Full rows are common and need no scan.
	if last := b.frame.Width - 1; last >= 0 && !isBlankGlyph(b.frame.At(last, y)) {
		return last + 1
	}
	var runeScratch [textScanCells]rune
	var columnScratch [textScanCells]int
	runes, columns := b.frame.AppendRowText(runeScratch[:0], columnScratch[:0], y)
	for i := len(runes) - 1; i >= 0; i-- {
		if runes[i] != ' ' { // AppendRowText reports a zero rune as a space.
			return columns[i] + max(renderer.RuneWidth(runes[i]), 1)
		}
	}
	return 0
}

// holdsCursor reports whether a cursor on row y has a place to keep: the row
// was written or continues another. Anywhere on an untouched row is the same.
func (b *buffer) holdsCursor(y int) bool {
	if y >= b.frame.Height {
		return false // a collapsed screen has no rows
	}
	return b.bound(y).End > 0 || (y > 0 && b.bound(y-1).Soft) || b.textEnd(y) > 0
}

// hydrate raises each extent over every cell that differs from the default
// blank, so that reflow reads all that is visible.
func (b *buffer) hydrate() {
	for y := range b.boundaries {
		b.boundaries[y].End = b.extent(y)
	}
}

// extent is the extent hydrate gives row y.
func (b *buffer) extent(y int) int {
	for x := b.frame.Width - 1; x >= b.boundaries[y].End; x-- {
		if !b.frame.At(x, y).Equal(renderer.BlankCell()) {
			return x + 1
		}
	}
	return b.boundaries[y].End
}

type bufferCursor struct{ row, col int }

func (b *buffer) hasSoft() bool {
	for _, boundary := range b.boundaries {
		if boundary.Soft {
			return true
		}
	}
	return false
}

// needsReflow reports whether a resize to width changes which characters share
// a row, or would leave the active cursor beyond the new right edge.
func (b *buffer) needsReflow(width int, active *bufferCursor) bool {
	if width == b.frame.Width {
		return false
	}
	if b.hasSoft() {
		return true
	}
	if width > b.frame.Width {
		return false
	}
	if active != nil && active.col > width && b.holdsCursor(active.row) {
		return true
	}
	for y := range b.frame.Height {
		// An extent bounds the text of its row, so only a longer one, or none,
		// needs the cells read.
		if end := b.boundaries[y].End; (end == 0 || end > width) && b.textEnd(y) > width {
			return true
		}
	}
	return false
}

// resizeFixed copies physical rows one to one, cutting them at the new width.
// It is the path of the alternate screen, and of the primary screen when no row
// has to wrap or join, which avoids all logical-line scratch state. keepText
// sends rows above the cursor to history rather than drop the text below it.
func (b *buffer) resizeFixed(width, height int, active, saved *bufferCursor, keepText bool) ([][]renderer.Cell, []LineBound, []RowID) {
	anchor := 0
	if active != nil {
		anchor = active.row
	}
	// bottom is the row the viewport should reach: the cursor's, or the last one
	// holding text below it. The cursor's row never leaves the top.
	bottom := anchor
	if keepText {
		for y := b.frame.Height - 1; y > anchor && y >= height; y-- {
			if b.textEnd(y) > 0 {
				bottom = y
				break
			}
		}
	}
	shift := clamp(bottom-(height-1), 0, min(anchor, max(b.frame.Height-height, 0)))
	evicted := make([][]renderer.Cell, 0, shift)
	evictedBounds := make([]LineBound, 0, shift)
	evictedIDs := make([]RowID, 0, shift)
	for y := range shift {
		evicted = append(evicted, b.frame.Row(y))
		// The evicted row keeps its source width, so its extent needs no clamping.
		evictedBounds = append(evictedBounds, b.boundaries[y])
		evictedIDs = append(evictedIDs, b.rowIDs[y])
	}
	// Read before the boundaries are overwritten in place below.
	held := active != nil && b.holdsCursor(active.row)
	// Fixed-line resizes can retain the boundary backing store. In particular,
	// keep its capacity through a short viewport so the common shrink/grow
	// sequence does not add metadata allocation to every resize epoch.
	boundaries := b.boundaries
	if cap(boundaries) < height {
		boundaries = make([]LineBound, height)
	} else {
		boundaries = boundaries[:height]
	}
	next := buffer{frame: renderer.NewFrame(width, height), boundaries: boundaries, rowIDs: make([]RowID, height)}
	copied := 0
	for y := range height {
		sy := y + shift
		if sy >= b.frame.Height {
			break
		}
		for x := range min(width, b.frame.Width) {
			next.frame.Set(x, y, b.frame.At(x, sy))
		}
		next.boundaries[y] = b.boundaries[sy]
		next.rowIDs[y] = b.rowIDs[sy]
		next.boundaries[y].End = min(next.boundaries[y].End, width)
		repairFrameRow(next.frame, y)
		copied++
	}
	clear(next.boundaries[copied:])
	// A dropped row takes the soft link to it along.
	if keepText && height > 0 && shift+height < b.frame.Height {
		next.boundaries[height-1].Soft = false
	}
	for i, cur := range [2]*bufferCursor{active, saved} {
		if cur != nil {
			// Only a cursor at the very edge waits to wrap: not one on an
			// untouched row, nor a saved one from further right.
			limit := width
			if keepText && ((i == 0 && cur.col >= width && !held) || (i == 1 && cur.col > width)) {
				limit = width - 1
			}
			cur.row = clamp(cur.row-shift, 0, height-1)
			cur.col = clamp(cur.col, 0, limit)
		}
	}
	*b = next
	return evicted, evictedBounds, evictedIDs
}

type reflowPoint struct {
	line, offset int
	row, col     int
	held         bool // active cursor only, see holdsCursor
}

// cursorReflowPoints maps source cursor positions to offsets in their logical
// lines. There are exactly two callers (active and DECSC), so this stays flat
// and stack allocated rather than building a row/column lookup map.
func (b *buffer) cursorReflowPoints(active, saved *bufferCursor) [2]reflowPoint {
	points := [2]reflowPoint{{line: -1}, {line: -1}}
	cursors := [2]*bufferCursor{active, saved}
	for start := 0; start < b.frame.Height; {
		end := start
		for b.boundaries[end].Soft && end+1 < b.frame.Height {
			end++
		}
		for i, cur := range cursors {
			if cur == nil || cur.row < start || cur.row > end {
				continue
			}
			offset := 0
			for y := start; y < cur.row; y++ {
				offset += b.boundaries[y].End
			}
			// On the last row of a line, a column past the extent is kept.
			col := clamp(cur.col, 0, b.frame.Width)
			if cur.row < end {
				col = min(col, b.boundaries[cur.row].End)
			}
			points[i] = reflowPoint{line: start, offset: offset + col}
		}
		start = end + 1
	}
	return points
}

// resize lays out only the current grid: lines too long for width wrap and
// soft-wrapped lines join. It does two direct, bounded passes: the first maps
// both cursors and counts rows; the second writes only the retained viewport
// (and the rows genuinely evicted to history) and never materializes logical
// lines, per-cell position maps, or temporary output rows.
func (b *buffer) resize(width, height int, active, saved *bufferCursor) ([][]renderer.Cell, []LineBound, []RowID) {
	if !b.needsReflow(width, active) {
		return b.resizeFixed(width, height, active, saved, true)
	}
	// Only reflow needs meaningful extents; hard physical rows are copied as
	// cells, so scanning blank rows on the shell fast path is wasted work.
	// Whether the cursor has a place to keep is read before its row is extended.
	// The saved cursor never extends a line: it does not shape the layout.
	held := active != nil && b.holdsCursor(active.row)
	b.hydrate()
	// On a soft row the columns past the extent are padding, not text.
	if active != nil && !b.bound(active.row).Soft {
		b.content(active.row, active.col)
	}

	points := b.cursorReflowPoints(active, saved)
	points[0].held = held
	rows, textRows := b.layoutReflow(width, &points, nil, 0, nil, nil, nil, nil)
	anchor := 0
	if active != nil {
		anchor = points[0].row
	}
	// Blank rows at the bottom go first, then rows above the cursor's, as many as
	// the text needs. What still does not fit below the cursor is dropped.
	shift := clamp(max(anchor+1, textRows)-height, 0, min(anchor, max(rows-height, 0)))
	next := newBuffer(width, height)
	var evicted [][]renderer.Cell
	var evictedCells []renderer.Cell
	var evictedBounds []LineBound
	var evictedIDs []RowID
	if shift > 0 {
		// History needs owned rows. One flat backing store replaces a temporary
		// allocation per evicted output row.
		evicted = make([][]renderer.Cell, shift)
		evictedCells = make([]renderer.Cell, shift*width)
		evictedBounds = make([]LineBound, shift)
		evictedIDs = make([]RowID, shift)
		for y := range evicted {
			evicted[y] = evictedCells[y*width : (y+1)*width]
		}
	}
	b.layoutReflow(width, &points, next, shift, b.rowIDs, evictedCells, evictedBounds, evictedIDs)
	if height > 0 && shift+height < rows {
		next.boundaries[height-1].Soft = false
	}
	for i, cur := range [2]*bufferCursor{active, saved} {
		if cur != nil {
			cur.row = clamp(points[i].row-shift, 0, height-1)
			cur.col = clamp(points[i].col, 0, width)
		}
	}
	*b = *next
	return evicted, evictedBounds, evictedIDs
}

// layoutReflow maps source offsets and, when dst is non-nil, emits only rows in
// [shift, shift+dst.height). Rows before shift are written straight into the
// contiguous eviction backing store. It returns the logical output height and
// the height down to the last row holding a character.
//
// Blank cells after the last character of a line (and past its cursors) never
// add a row: a coloured tail is cut at the right edge.
func (b *buffer) layoutReflow(width int, points *[2]reflowPoint, dst *buffer, shift int, sourceIDs []RowID, evicted []renderer.Cell, evictedBounds []LineBound, evictedIDs []RowID) (height, textRows int) {
	row, col := 0, 0
	setRowID := func(outputRow int, id RowID) {
		if id == 0 {
			return
		}
		switch {
		case outputRow < shift:
			if outputRow < len(evictedIDs) {
				evictedIDs[outputRow] = id
			}
		case dst != nil && outputRow < shift+dst.frame.Height:
			dst.rowIDs[outputRow-shift] = id
		}
	}
	blankOutput := func(outputRow int) {
		if outputRow < shift {
			out := evicted[outputRow*width : (outputRow+1)*width]
			for i := range out {
				out[i] = renderer.BlankCell()
			}
		}
	}
	setOutput := func(outputRow, column int, cell renderer.Cell) {
		if outputRow < shift {
			evicted[outputRow*width+column] = cell
			return
		}
		if dst != nil && outputRow < shift+dst.frame.Height {
			dst.frame.Set(column, outputRow-shift, cell)
		}
	}
	blankOutput(0)
	finishRow := func(soft bool) {
		// An output row belongs either to history or to the retained viewport, and
		// only this pass knows where it ended, so both destinations are written here.
		bound := LineBound{End: col, Soft: soft}
		switch {
		case row < shift:
			if evictedBounds != nil {
				evictedBounds[row] = bound
			}
		case dst != nil && row < shift+dst.frame.Height:
			dst.boundaries[row-shift] = bound
		}
		row++
		col = 0
		if dst != nil {
			blankOutput(row)
		}
	}
	setPoint := func(line, offset, pointRow, pointCol int) {
		for i := range points {
			if points[i].line == line && points[i].offset == offset {
				points[i].row, points[i].col = pointRow, pointCol
			}
		}
	}
	for start := 0; start < b.frame.Height; {
		end := start
		for b.boundaries[end].Soft && end+1 < b.frame.Height {
			end++
		}
		// keep is the length that must be laid out whatever rows it takes.
		keep := 0
		before := 0
		for y := start; y <= end; y++ {
			if n := b.textEnd(y); n > 0 {
				keep = before + n
			}
			before += b.boundaries[y].End
		}
		// The active cursor past the text holds its place, except on an
		// untouched line.
		written := keep > 0 || (points[0].line == start && points[0].held)
		if written && points[0].line == start {
			keep = max(keep, points[0].offset)
		}
		offset := 0
		sourceID := RowID(0)
		if start < len(sourceIDs) {
			sourceID = sourceIDs[start]
		}
		// A source row that starts in a partially filled output row has already
		// inherited that row's identity. Continuation rows created by wrapping
		// receive fresh IDs from the owning Screen after this pass.
		if col == 0 {
			setRowID(row, sourceID)
		}
		truncated := false
		for y := start; y <= end && !truncated; y++ {
			limit := b.boundaries[y].End
			for x := 0; x < limit; {
				cell := b.frame.At(x, y)
				if cell.Continuation { // Repair malformed rows by dropping orphaned tails.
					setPoint(start, offset, row, col)
					x++
					offset++
					continue
				}
				wide := renderer.RuneWidth(cell.Rune) == 2 && x+1 < limit && b.frame.At(x+1, y).Continuation
				w := 1
				if wide && width >= 2 {
					w = 2
				}
				if col+w > width && col > 0 {
					if offset >= keep {
						truncated = true
						break
					}
					finishRow(true)
				}
				setPoint(start, offset, row, col)
				if !isBlankGlyph(cell) {
					textRows = row + 1
				}
				if wide && width >= 2 {
					setOutput(row, col, cell)
					setOutput(row, col+1, b.frame.At(x+1, y))
					setPoint(start, offset+1, row, col+1)
					col += 2
					x += 2
					offset += 2
					continue
				}
				if wide {
					cell.Rune = '\uFFFD'
					cell.Continuation = false
				}
				setOutput(row, col, cell)
				col++
				x++
				offset++
			}
		}
		setPoint(start, offset, row, col)
		// Place the cursors the line was not laid out up to.
		for i := range points {
			if points[i].line != start {
				continue
			}
			if i == 0 && !written && points[i].offset >= width {
				points[i].row, points[i].col = row, min(col, width-1)
			} else if points[i].offset > offset {
				points[i].row, points[i].col = row, min(col+points[i].offset-offset, width-1)
			}
		}
		finishRow(false)
		start = end + 1
	}
	return row, textRows
}
