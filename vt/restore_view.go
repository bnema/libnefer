package vt

import (
	"fmt"
	"slices"

	renderer "bnema.dev/libnefer/vt/core"
)

// restoredViewRowIDs is more than the rows a layout can number: a transcript
// holds at most maxHistoryRows rows and maxHistoryCells cells.
const restoredViewRowIDs = 1 << 22

// NewScreenWithRestoredView reopens a saved terminal for a new program. It
// takes what NewScreenWithRecoveryTranscript takes, validates it the same way
// and returns the same errors, but shows the last transcript rows in the view,
// the older ones going to the history after the sealed and tail rows.
//
// The transcript rows are laid out at the new size as Resize lays out the
// primary screen: they keep their colors, attributes and wide cells, and soft
// wrapped lines wrap and join again. Blank rows at the end of the transcript are
// dropped, coloured or not. The cursor is at column 0 below the last row, which
// scrolls when the view is full. What the new program prints starts a new
// logical line, also below a wrapped row. Nothing else of the former program
// remains: pen, modes and margins are those of a new screen.
//
// The sealed and tail rows keep their width and row IDs, in the order they were
// saved in, which is not always that of the IDs. The transcript rows are in
// increasing ID order: they keep their IDs up to the first one out of order, and
// get new, higher ones from there.
//
// A screen saved while the alternate screen was active shows the primary screen
// followed by the picture of the alternate one, both as plain rows.
//
// Without columns or rows there is no view, and all rows go to the history. A
// row that the new width makes too large for the byte limit is left out of the
// history, as Resize does; with a byte limit below 256 rows, restoring a large
// transcript is slow.
//
// The transcript must have rows of one width, as RecoveryTranscriptSnapshot
// writes them. A width beyond 1,920,000 cells divided by the number of
// transcript rows is refused; the width the screen was saved at never is.
func NewScreenWithRestoredView(width, height int, config HistoryConfig, sealed [][]byte, tail, transcript []byte) (*Screen, error) {
	invalid := func() (*Screen, error) { return nil, fmt.Errorf("restore recovery transcript: %w", errInvalidHistory) }
	// The layout and the view number rows from the next ID: all must stay IDs
	// that MarshalLive accepts.
	const idLimit = maxLiveRowID - restoredViewRowIDs
	if width <= 0 || height <= 0 {
		screen, err := NewScreenWithRecoveryTranscript(width, height, config, sealed, tail, transcript)
		if err != nil {
			return nil, err
		}
		if screen.nextRowID > idLimit {
			return invalid()
		}
		screen.history.endLastLine()
		return screen, nil
	}
	history, view, err := restoreBeforeTranscript(config, sealed, tail, transcript)
	if err != nil {
		return nil, err
	}
	// One row, decoded in turn: growing it, or a second one, would double the
	// memory that a very wide row takes.
	widest := 0
	for _, chunk := range view.chunks {
		widest = max(widest, chunk.width)
	}
	scratch := make([]renderer.Cell, 0, widest)
	// The rows NewScreenWithRecoveryTranscript would refuse.
	for _, chunk := range view.chunks {
		for i := range chunk.len() {
			if history.maxRows == 0 {
				break
			}
			scratch = chunk.frameView().AppendRow(scratch[:0], chunk.start+i)
			if !history.holds(scratch) {
				return nil, fmt.Errorf("restore recovery transcript: %w", ErrHistoryRowTooLarge)
			}
		}
	}
	saved, ok := transcriptBuffer(view, width, scratch)
	if !ok {
		return invalid()
	}

	screen := NewScreenWithHistory(width, height, config)
	screen.history = history
	counter := max(history.nextRowID, view.nextRowID, RowID(1))
	if counter > idLimit || uint64(height) > uint64(idLimit-counter) {
		return invalid()
	}
	screen.nextRowID = counter - 1
	if saved == nil {
		history.endLastLine()
		for i := range screen.buffer.rowIDs {
			screen.buffer.rowIDs[i] = screen.nextRowIDValue()
		}
		return screen, nil
	}

	cursor := bufferCursor{row: saved.frame.Height - 1}
	evicted, bounds, ids := saved.resize(width, height, &cursor, nil)
	// A reflow numbers the rows it adds after all the others: number again
	// from the first row that is out of order.
	var last RowID
	if n := history.rows; n > 0 {
		last = history.View().RowID(n - 1)
	}
	for _, rows := range [2][]RowID{ids, saved.rowIDs} {
		for i := range rows {
			if rows[i] <= last {
				rows[i] = screen.nextRowIDValue()
			}
			last = rows[i]
		}
	}
	if history.maxRows != 0 {
		for i, row := range evicted {
			if !history.holds(row) {
				continue
			}
			// The IDs are known to be distinct: AppendWithID would search
			// the whole history for each one.
			if err := history.appendRow(row, bounds[i], ids[i]); err != nil {
				return nil, fmt.Errorf("restore recovery transcript: %w", err)
			}
		}
		clear(history.payloadScratch)
	}
	screen.buffer, screen.frame = saved, saved.frame
	screen.Row = cursor.row
	return screen, nil
}

// endLastLine makes the newest row the end of its logical line, so that what a
// new program prints does not join it. A chunk is replaced, never changed.
func (h *History) endLastLine() {
	if n := len(h.tailBounds); n > 0 {
		h.tailBounds[n-1].Soft, h.cachedTail = false, nil
	} else if n := len(h.chunks); n > 0 {
		chunk := *h.chunks[n-1]
		chunk.bounds = slices.Clone(chunk.bounds)
		chunk.bounds[len(chunk.bounds)-1].Soft = false
		h.chunks[n-1], h.privateHead = &chunk, nil
	}
}

// holds reports whether row fits the byte limit. It prepares the accounting
// that appendRow needs.
func (h *History) holds(row []renderer.Cell) bool {
	clear(h.payloadScratch)
	return historyRowBaseLogicalBytes(len(row))+renderer.StyleRecordLogicalBytes <= h.maxBytes && h.prepareRowStyles(row) <= h.maxBytes
}

// transcriptBuffer returns the transcript rows up to the last one that shows a
// character, as a grid with an empty row below them for the cursor, or nil when
// there is none. It fails when the rows differ in width, or when laying them out
// at width would be too large. scratch holds a row of any of its chunks.
func transcriptBuffer(view HistoryView, width int, scratch []renderer.Cell) (*buffer, bool) {
	if view.rows == 0 {
		return nil, true
	}
	// Shapes are checked before any row is read.
	columns := view.chunks[0].width
	for _, chunk := range view.chunks {
		if chunk.width != columns {
			return nil, false
		}
	}
	// The codec bounds rows times columns, so the saved width always passes; a
	// new width must not multiply that.
	if width > maxHistoryCells/view.rows {
		return nil, false
	}
	rows, y := 0, 0
	for _, chunk := range view.chunks {
		for i := range chunk.len() {
			scratch = chunk.frameView().AppendRow(scratch[:0], chunk.start+i)
			y++
			if slices.ContainsFunc(scratch, func(cell renderer.Cell) bool { return !cell.Continuation && !isBlankGlyph(cell) }) {
				rows = y
			}
		}
	}
	if rows == 0 {
		return nil, true
	}
	b := newBuffer(columns, rows+1)
	y = 0
	for _, chunk := range view.chunks {
		for i := range min(chunk.len(), rows-y) {
			scratch = chunk.frameView().AppendRow(scratch[:0], chunk.start+i)
			b.frame.WriteRow(y, 0, scratch)
			b.boundaries[y], b.rowIDs[y] = chunk.bounds[i], chunk.rowIDs[i]
			y++
		}
	}
	b.boundaries[rows-1].Soft = false
	return b, true
}
