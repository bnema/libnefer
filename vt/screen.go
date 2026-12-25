package vt

import (
	"unicode/utf8"

	renderer "bnema.dev/libnefer/vt/core"
	"bnema.dev/libnefer/vt/protocol/kittygraphics"
)

// maxEscapeBufferLen must stay large enough for OSC 52 clipboard payloads of
// copymode.OSC52MaxPayloadBytes after base64 expansion plus the OSC wrapper.
// vt does not import copymode, so keep this value in sync if that cap changes.
const maxEscapeBufferLen = 128 * 1024

// Kitty graphics APCs have their own protocol limit. Keep this separate from
// the ordinary escape-string limit so a fragmented image does not get fed
// through the text path or truncated at the OSC clipboard bound.
const maxKittyEscapeBufferLen = int(kittygraphics.DefaultMaxAPCBytes) + 5

// maxRetainedEscapeBufferCap bounds the capacity of the escape scratch buffers
// kept between writes so that a single huge APC does not pin its memory, while
// ordinary fragmented uploads still reuse their buffer.
const maxRetainedEscapeBufferCap = 1 << 20

const (
	// ColorSchemeReportDark is the DEC 2031 dark-scheme report.
	ColorSchemeReportDark = "\x1b[?997;1n"
	// ColorSchemeReportLight is the DEC 2031 light-scheme report.
	ColorSchemeReportLight = "\x1b[?997;2n"
)

type Screen struct {
	frame renderer.Frame
	Row   int
	Col   int
	Style renderer.Style
	// OnLineEvicted is called just before a full-width upward scroll recycles
	// and blanks rows. The callback receives a stable copy of each evicted row.
	// Rows which CSI 3J erases from the history are not reported; see
	// History.Erasures.
	OnLineEvicted func([]renderer.Cell)
	// OnResponse is called synchronously from Write with reply bytes that the
	// emulator must send back to the child process (DA, DSR, and ANSI/DEC mode
	// query reports). The host wires it to the PTY input. Nil disables responses.
	OnResponse func([]byte)
	// OnBell is called synchronously from Write for each lone BEL (0x07)
	// outside escape sequences. BELs that terminate an OSC never fire it.
	// Nil disables bell reporting.
	OnBell func()
	// OnNotify is called synchronously from Write for explicit terminal
	// notifications: OSC 9 (body only) and OSC 777 "notify" (title;body).
	// Other non-clipboard OSC payloads remain discarded. Nil disables it.
	OnNotify func(title, body string)
	// OnProgress is called synchronously from Write for OSC 9;4 progress
	// transitions that request attention: active progress cleared or first entry
	// into error state. Nil disables progress reporting.
	OnProgress func(errored bool)
	// OnClipboard is called synchronously from Write for a complete OSC 52
	// clipboard set request from the child. The OSC 52 selection field is
	// accepted but ignored; the callback receives only the raw base64 payload.
	// Clipboard queries (data == "?") and malformed payloads are ignored and
	// never invoke it. Nil disables it.
	OnClipboard func(b64 string)

	history *History
	buffer  *buffer

	nextRowID RowID
	geometry  Geometry

	defaultFG          renderer.RGB
	defaultBG          renderer.RGB
	defaultColorsKnown bool
	terminalTitle      string

	damage                 []renderer.Damage
	damageGeneration       uint64
	damageSaturated        bool
	damageFullRedrawSticky bool
	escapeBuf              []byte
	combineBuf             []byte
	evictScratch           []renderer.Cell
	discard                byte // kind of the oversized sequence being ignored, or 0; see startDiscard
	kittyPendingDisplay    *kittygraphics.Controls
	csiScratch             []int
	sgrScratch             []int

	scrollTop             int
	scrollBottom          int
	savedCursor           cursorState
	alternate             *screenState
	graphics              *screenGraphicsState
	syncUpdateActive      bool
	progressState         int
	cursorVisible         bool
	cursorStyle           int
	cursorStyleSet        bool
	mouseMode             int
	mouseSGR              bool
	bracketedPaste        bool
	kittyKeyboard         kittyKeyboardStack
	originMode            bool
	insertMode            bool
	autoWrapMode          bool
	applicationCursorMode bool
	colorSchemeMode       bool
	colorSchemeLight      bool
	colorSchemeSet        bool
	// charsets holds the final byte designated to G0 and G1 (ESC ( F and
	// ESC ) F); shiftOut selects G1 into GL (SO) instead of G0 (SI).
	charsets [2]byte
	shiftOut bool
	// lastPrinted is the last graphic rune written, repeated by REP.
	lastPrinted rune
}

func NewScreen(width, height int) *Screen {
	s := &Screen{
		Style:            renderer.DefaultStyle(),
		damage:           []renderer.Damage{renderer.FullRedraw()},
		damageGeneration: 1,
		cursorVisible:    true,
		autoWrapMode:     true,
		geometry:         Geometry{Cols: width, Rows: height},
	}
	s.buffer = s.newBuffer(width, height)
	s.frame = s.buffer.frame
	s.resetScrollRegion()
	return s
}

// NewScreenWithHistory creates a screen that records rows evicted from its
// primary screen into bounded immutable terminal history. It panics on an
// invalid config: call HistoryConfig.Validate on user input first.
func NewScreenWithHistory(width, height int, config HistoryConfig) *Screen {
	s := NewScreen(width, height)
	s.history = NewHistory(config)
	return s
}

// History returns this screen's terminal history, or nil when history was not
// configured with NewScreenWithHistory. The pointer does not change, but CSI 3J
// empties the history during Write; see History.Erasures.
func (s *Screen) History() *History { return s.history }

// Columns returns the visible grid width.
func (s *Screen) Columns() int {
	if s == nil || s.buffer == nil {
		return 0
	}
	return s.buffer.frame.Width
}

// Rows returns the visible grid height.
func (s *Screen) Rows() int {
	if s == nil || s.buffer == nil {
		return 0
	}
	return s.buffer.frame.Height
}

// Cell returns the semantic cell at x, y. Coordinates must be inside the
// visible grid.
func (s *Screen) Cell(x, y int) renderer.Cell {
	return s.buffer.frame.At(x, y)
}

// RowCells returns an owned copy of visible row y, or nil when y is out of range.
func (s *Screen) RowCells(y int) []renderer.Cell {
	if s == nil || s.buffer == nil || y < 0 || y >= s.buffer.frame.Height {
		return nil
	}
	return s.buffer.frame.Row(y)
}

// LineBounds returns an owned copy of the live grid's per-row logical extents,
// indexed like Frame rows. It returns nil when the screen has no buffer.
func (s *Screen) LineBounds() []LineBound {
	if s == nil || s.buffer == nil {
		return nil
	}
	return append([]LineBound(nil), s.buffer.boundaries...)
}

// Write applies program output. An escape sequence or a character that data ends
// in the middle of waits for the next Write. Snapshots and transcripts do not
// have it. A resize drops the sequence, which may depend on the old size, and
// keeps the character. A sequence that is too long is ignored up to its end.
//
// CAN and SUB cancel a sequence. An ESC ends it and starts another one: a control
// string is then applied as if ST had ended it, except for OSC 52 and Kitty
// commands. Those may have been cut, and are ignored unless a second ESC follows,
// as in tmux passthrough.
func (s *Screen) Write(data []byte) {
	if len(s.escapeBuf) == 0 {
		s.trimEscapeBuffers()
	} else if isKittyEscapeContinuation(s.escapeBuf, data) {
		// A Kitty APC sits between any earlier graphic and what follows. An
		// empty write has not identified the buffered escape yet.
		if len(data) > 0 {
			s.lastPrinted = 0
		}
		prefix := s.escapeBuf
		s.escapeBuf = nil
		data = s.continueKittyEscape(prefix, data)
		if len(data) == 0 {
			return
		}
	}
	if len(s.escapeBuf) > 0 {
		// Reuse a bounded scratch buffer: data is consumed before Write returns
		// and nothing retains slices of it (the partial-escape path copies).
		// Detach it while in use: callbacks invoked below may call Write
		// re-entrantly, and that inner Write must not overwrite bytes this
		// Write is still reading.
		need := len(s.escapeBuf) + len(data)
		combined := s.combineBuf[:0]
		s.combineBuf = nil
		if cap(combined) < need {
			combined = make([]byte, 0, need)
		}
		combined = append(combined, s.escapeBuf...)
		combined = append(combined, data...)
		defer func() {
			if s.combineBuf == nil && cap(combined) <= maxRetainedEscapeBufferCap {
				s.combineBuf = combined[:0]
			}
		}()
		data = combined
		if cap(s.escapeBuf) > maxRetainedEscapeBufferCap {
			s.escapeBuf = nil
		} else {
			s.escapeBuf = s.escapeBuf[:0]
		}
	}
	if s.discard != 0 {
		data = data[s.consumeDiscard(data):]
	}

	for len(data) > 0 {
		if data[0] == 0x1b {
			limit := maxEscapeBufferLen
			if isKittyEscapePrefix(data) {
				limit = maxKittyEscapeBufferLen
			}
			consumed, partial := s.consumeEscape(data[:min(len(data), limit)])
			if consumed > 0 {
				// A completed sequence (including REP itself) ends REP eligibility.
				s.lastPrinted = 0
				data = data[consumed:]
				continue
			}
			if partial {
				if len(data) > 1 && data[1] != '[' {
					s.lastPrinted = 0 // it cannot become REP
				}
				if len(data) <= limit {
					s.escapeBuf = append(s.escapeBuf[:0], data...)
					return
				}
				kind := data[1]
				if isKittyEscapePrefix(data) {
					kind = 'G'
				}
				s.startDiscard(kind)
				if data[limit-1] == 0x1b {
					limit--
				}
				data = data[limit:]
				data = data[s.consumeDiscard(data):]
				continue
			}
		}
		if n := s.putASCII(data); n > 0 {
			data = data[n:]
			continue
		}
		r, size := utf8.DecodeRune(data)
		if r == utf8.RuneError && size == 1 {
			if !utf8.FullRune(data) { // cut: the next Write brings the rest
				s.escapeBuf = append(s.escapeBuf[:0], data...)
				return
			}
			data = data[1:]
			continue
		}
		s.putRune(r)
		data = data[size:]
	}
}

func isKittyEscapePrefix(data []byte) bool {
	if len(data) == 0 || data[0] != 0x1b {
		return false
	}
	if len(data) > 1 && data[1] != '_' {
		return false
	}
	return len(data) < 3 || data[2] == 'G'
}

func isKittyEscapeContinuation(prefix, data []byte) bool {
	if !isKittyEscapePrefix(prefix) {
		return false
	}
	if len(data) == 0 {
		return true
	}
	if len(prefix) == 1 {
		return len(data) > 1 && data[0] == '_' && data[1] == 'G'
	}
	if len(prefix) == 2 {
		return data[0] == 'G'
	}
	return true
}

// dropEscape forgets an unfinished escape sequence, but not an unfinished
// character.
func (s *Screen) dropEscape() {
	if len(s.escapeBuf) > 0 && s.escapeBuf[0] == 0x1b {
		s.escapeBuf = s.escapeBuf[:0]
	}
	s.discard = 0
}

// trimEscapeBuffers drops oversized idle escape scratch buffers.
func (s *Screen) trimEscapeBuffers() {
	if cap(s.escapeBuf) > maxRetainedEscapeBufferCap {
		s.escapeBuf = nil
	}
	if cap(s.combineBuf) > maxRetainedEscapeBufferCap {
		s.combineBuf = nil
	}
}

// recycleEscapeBuf keeps buf's capacity for the next fragmented escape when no
// other buffer has been installed meanwhile. Callers must be done with buf.
func (s *Screen) recycleEscapeBuf(buf []byte) {
	if s.escapeBuf == nil && cap(buf) <= maxRetainedEscapeBufferCap {
		s.escapeBuf = buf[:0]
	}
}

// continueKittyEscape completes or extends the pending Kitty APC in prefix,
// which is the Screen's former escapeBuf (s.escapeBuf is nil on entry). The
// protocol adapter copies whatever it retains from a dispatched APC, so prefix
// is recycled afterwards instead of being reallocated for every APC.
func (s *Screen) continueKittyEscape(prefix, data []byte) []byte {
	if len(prefix) > 3 && prefix[len(prefix)-1] == 0x1b && len(data) != 0 {
		if data[0] != '\\' && data[0] != 0x1b {
			s.abortKittyPendingDisplay()
			s.recycleEscapeBuf(prefix)
		} else {
			s.finishKittyEscape(prefix, []byte{'\\'})
		}
		if data[0] == '\\' {
			return data[1:]
		}
		s.escapeBuf = append(s.escapeBuf[:0], 0x1b) // it starts what data continues
		return data
	}
	if body, next, ok := stringEnd(data, 0, 0x9c); ok {
		switch {
		case body < 0 || cutAt(data, body, next):
			s.abortKittyPendingDisplay()
			s.recycleEscapeBuf(prefix)
		case next == body:
			s.finishKittyEscape(append(prefix, data[:body]...), []byte("\x1b\\"))
		default:
			s.finishKittyEscape(prefix, data[:next])
		}
		return data[next:]
	}
	remaining := maxKittyEscapeBufferLen - len(prefix)
	if len(data) <= remaining {
		s.escapeBuf = append(prefix, data...)
		return nil
	}
	s.startDiscard('G')
	s.recycleEscapeBuf(prefix)
	tail := data[remaining:]
	return tail[s.consumeDiscard(tail):]
}

// finishKittyEscape dispatches prefix+terminated, or aborts when the framed
// APC would exceed the Kitty escape bound, then recycles prefix.
func (s *Screen) finishKittyEscape(prefix, terminated []byte) {
	if len(prefix)+len(terminated) > maxKittyEscapeBufferLen {
		s.abortKittyPendingDisplay()
		s.recycleEscapeBuf(prefix)
		return
	}
	apc := append(prefix, terminated...)
	s.dispatchKittyGraphics(apc)
	s.recycleEscapeBuf(apc)
}

// startDiscard ignores the rest of a sequence that reached its limit. kind is its
// second byte, or 'G' for a Kitty command.
func (s *Screen) startDiscard(kind byte) {
	if kind == 'G' {
		s.abortKittyPendingDisplay()
	}
	s.discard = kind
	s.lastPrinted = 0
}

// consumeDiscard returns how much of data belongs to the ignored sequence. It
// ends where the consume function of its kind would end it. An ESC is left: it
// starts ST or another sequence.
func (s *Screen) consumeDiscard(data []byte) int {
	for i, b := range data {
		end := b == 0x18 || b == 0x1a
		switch s.discard {
		case '[':
			end = end || b >= '@' && b <= '~'
		case ']':
			end = end || b == 0x07
		case 'G':
			end = end || b == 0x9c
		}
		if end || b == 0x1b {
			s.discard = 0
			if end {
				i++
			}
			return i
		}
	}
	return len(data)
}

// stringEnd looks for the end of a control string in data[from:]: ST, the byte
// terminator, or an ESC that starts another sequence, which ends the string too.
// CAN and SUB cancel it: body is then -1. data[next:] is what follows. An ESC at
// the end of data is not decided yet.
func stringEnd(data []byte, from int, terminator byte) (body, next int, ok bool) {
	for i := from; i < len(data); i++ {
		switch b := data[i]; {
		case b == 0x18 || b == 0x1a:
			return -1, i + 1, true
		case b == 0x1b && i+1 == len(data):
			return 0, 0, false
		case b == 0x1b && data[i+1] == '\\':
			return i, i + 2, true
		case b == 0x1b:
			return i, i, true
		case b == terminator:
			return i, i + 1, true
		}
	}
	return 0, 0, false
}

func (s *Screen) consumeEscape(data []byte) (consumed int, partial bool) {
	if len(data) < 2 {
		return 0, true
	}
	switch data[1] {
	case ']':
		return s.consumeOSC(data)
	case 'P':
		return consumeSTString(data)
	case '_':
		if len(data) >= 3 && data[2] == 'G' {
			return s.consumeKittyGraphics(data)
		}
		return consumeSTString(data)
	case '^', 'X':
		return consumeSTString(data)
	case '[':
		return s.consumeCSI(data)
	case '=':
		return 2, false
	case '>':
		return 2, false
	case '7':
		s.saveCursor()
		return 2, false
	case '8':
		s.restoreCursor()
		return 2, false
	case 'D':
		s.buffer.hard(s.Row)
		s.index()
		return 2, false
	case 'E':
		s.nextLine()
		return 2, false
	case 'M':
		s.reverseIndex()
		return 2, false
	case 'c':
		s.reset()
		return 2, false
	case 'H':
		return 2, false
	case '(', ')', '*', '+', '-', '.', '/':
		if len(data) < 3 {
			return 0, true
		}
		switch data[2] {
		case 0x1b:
			return 2, false
		case 0x18, 0x1a:
			return 3, false
		}
		switch data[1] {
		case '(':
			s.charsets[0] = data[2]
		case ')':
			s.charsets[1] = data[2]
		}
		return 3, false
	default:
		if data[1] >= 0x30 && data[1] <= 0x7e {
			return 2, false
		}
		return 0, false
	}
}

// cutAt reports whether the string that stringEnd found may have been cut: an ESC
// ended it that is neither ST nor doubled.
func cutAt(data []byte, body, next int) bool { return next == body && data[body+1] != 0x1b }

func consumeSTString(data []byte) (consumed int, partial bool) {
	_, next, ok := stringEnd(data, 2, 0x18)
	return next, !ok
}

// consumeKittyGraphics frames one exact ESC _ G APC and dispatches only its
// complete bytes to the protocol adapter. The ordinary parser never sees the
// APC body as text, and the adapter is allocated only on the first complete
// graphics command.
func (s *Screen) consumeKittyGraphics(data []byte) (consumed int, partial bool) {
	body, next, ok := stringEnd(data, 3, 0x9c)
	switch {
	case !ok:
		return 0, true
	case body < 0 || cutAt(data, body, next):
		s.abortKittyPendingDisplay()
	case next == body: // the adapter wants a terminator
		s.dispatchKittyGraphics(append(data[:body:body], "\x1b\\"...))
	default:
		s.dispatchKittyGraphics(data[:next])
	}
	return next, false
}

func (s *Screen) dispatchKittyGraphics(apc []byte) {
	// The session copies any payload it retains, so the APC bytes may be
	// borrowed for the duration of this call only.
	command, err := kittygraphics.ParseAPCBorrowed(apc)
	if err != nil {
		s.abortKittyPendingDisplay()
		// The parser keeps the controls of a command it wants answered, and
		// the session rejects it again with the reply.
		if command.Controls == (kittygraphics.Controls{}) {
			return
		}
	}
	if s.graphics == nil {
		s.graphics = newScreenGraphicsState()
	}
	controls := command.Controls
	pending := s.kittyPendingDisplay
	action := controls.Action
	if !controls.HasAction {
		action = kittygraphics.ActionTransmit
		if pending != nil {
			action = pending.Action
		}
	}
	display := action == kittygraphics.ActionTransmitDisplay || action == kittygraphics.ActionPut
	movementControls := controls
	if pending != nil {
		movementControls = *pending
	}
	if display {
		s.graphics.kitty.SetPendingPlacement(s.kittyCursorX(), s.kittyCursorY())
		cellWidth, cellHeight, _ := s.kittyCellPixels()
		s.graphics.kitty.SetCellPixels(cellWidth, cellHeight)
	}
	if display && controls.HasMore && controls.More == 1 {
		copy := controls
		s.kittyPendingDisplay = &copy
	}
	result, processErr := s.graphics.kitty.Process(command)
	if processErr != nil {
		s.abortKittyPendingDisplay()
	}
	for _, response := range result.Responses {
		s.respond(response)
	}
	if len(result.Mutations) != 0 {
		if display {
			mutation := result.Mutations[len(result.Mutations)-1]
			s.applyKittyCursorMovement(movementControls, mutation)
			s.kittyPendingDisplay = nil
		}
		// Graphics are rendered independently from Frame. A graphics mutation
		// still needs to wake consumers which only redraw on screen damage.
		s.fullRedraw()
	}
	// The session also ends an upload without its last chunk, as a delete does.
	// Its controls must not apply to the next image.
	if !s.graphics.kitty.HasPendingUpload() {
		s.kittyPendingDisplay = nil
	}
}

func (s *Screen) kittyCursorX() uint64 {
	if cellWidth, _, ok := s.kittyCellPixels(); ok {
		return uint64(s.kittyCursorColumn() * cellWidth)
	}
	return 0
}

func (s *Screen) kittyCursorColumn() int {
	if s.frame.Width <= 0 {
		return 0
	}
	return clamp(s.Col, 0, s.frame.Width-1)
}

func (s *Screen) kittyCursorY() uint64 {
	_, cellHeight, ok := s.kittyCellPixels()
	if ok {
		return uint64(s.Row * cellHeight)
	}
	return 0
}

func (s *Screen) kittyCellPixels() (width, height int, ok bool) {
	if !s.geometry.PixelsKnown() || s.geometry.Cols <= 0 || s.geometry.Rows <= 0 {
		return 0, 0, false
	}
	width = s.geometry.PixelWidth / s.geometry.Cols
	height = s.geometry.PixelHeight / s.geometry.Rows
	if width <= 0 || height <= 0 {
		return 0, 0, false
	}
	return width, height, true
}

func (s *Screen) applyKittyCursorMovement(c kittygraphics.Controls, mutation kittygraphics.Mutation) {
	if c.HasCursor && c.Cursor == 1 || s.frame.Width <= 0 || s.frame.Height <= 0 {
		return
	}
	columns, rows := s.kittyPlacementGridSize(c, mutation)
	targetColumn := s.kittyCursorColumn() + columns
	wraps := targetColumn >= s.frame.Width
	rowMoves := max(rows-1, 0)
	if wraps {
		rowMoves++
	}
	s.advanceKittyCursorRows(rowMoves)
	if wraps {
		s.Col = 0
	} else {
		s.Col = targetColumn
	}
}

func (s *Screen) advanceKittyCursorRows(rows int) {
	if rows <= 0 || s.frame.Height <= 0 {
		return
	}
	if s.Row >= s.scrollTop && s.Row <= s.scrollBottom {
		beforeScroll := s.scrollBottom - s.Row
		if rows <= beforeScroll {
			s.Row += rows
			return
		}
		s.Row = s.scrollBottom
		s.scrollUpRegion(s.scrollTop, s.scrollBottom, rows-beforeScroll)
		return
	}
	s.Row = min(s.Row+rows, s.frame.Height-1)
}

func (s *Screen) kittyPlacementGridSize(c kittygraphics.Controls, mutation kittygraphics.Mutation) (columns, rows int) {
	// c=0 and r=0 mean unset, as in Kitty.
	hasColumns := c.HasColumns && c.Columns != 0
	hasRows := c.HasRows && c.Rows != 0
	columns, rows = 1, 1
	if hasColumns {
		columns = max(kittyCursorAdvance(c.Columns), 1)
	}
	if hasRows {
		rows = max(kittyCursorAdvance(c.Rows), 1)
	}
	if hasColumns && hasRows || s.graphics == nil || s.graphics.scene == nil {
		return columns, rows
	}
	placement, ok := s.graphics.scene.Snapshot().Placement(mutation.ScenePlacementID)
	if !ok {
		return columns, rows
	}
	// Cell counts derived from a single c/r are already stored on the placement.
	if cells := placement.Cells(); !cells.Empty() {
		return max(kittyCursorAdvance(uint64(cells.Width)), 1), max(kittyCursorAdvance(uint64(cells.Height)), 1)
	}
	cellWidth, cellHeight, pixelsKnown := s.kittyCellPixels()
	if !pixelsKnown {
		return columns, rows
	}
	destination := placement.Destination()
	if !hasColumns {
		offset := destination.X % int64(cellWidth)
		columns = kittyPixelCellSpan(offset, destination.Width, cellWidth)
	}
	if !hasRows {
		offset := destination.Y % int64(cellHeight)
		rows = kittyPixelCellSpan(offset, destination.Height, cellHeight)
	}
	return columns, rows
}

func kittyPixelCellSpan(offset, size int64, cellSize int) int {
	if offset < 0 || size <= 0 || cellSize <= 0 {
		return 1
	}
	span := (offset + size + int64(cellSize) - 1) / int64(cellSize)
	if span <= 0 {
		return 1
	}
	if span > int64(^uint(0)>>1) {
		return int(^uint(0) >> 1)
	}
	return int(span)
}

func kittyCursorAdvance(value uint64) int {
	if value > uint64(^uint(0)>>1) {
		return int(^uint(0) >> 1)
	}
	return int(value)
}
