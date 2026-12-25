package vt

import (
	"encoding/binary"
	"errors"
	"fmt"
	"hash/crc32"
	"unicode/utf8"

	renderer "bnema.dev/libnefer/vt/core"
)

// A live screen is framed as "VTLS", a 4-byte version, the 8-byte length of the
// body, its 4-byte CRC-32C and the body, all big endian. The body holds the
// fields of Screen in the order of liveCodec.screen; the rows of each buffer
// are history blobs (see MarshalHistory).
const (
	liveMagic       = "VTLS"
	liveVersion     = 1
	liveHeaderBytes = 20

	// maxLiveColumns is the widest row one history blob can hold.
	maxLiveColumns = maxHistoryCells
	// maxLiveRowID leaves a restored screen room to allocate identities.
	maxLiveRowID = ^RowID(0) / 2
	// maxLiveSavedPosition bounds a saved cursor, which may lie outside a
	// screen that shrank since.
	maxLiveSavedPosition = 1<<31 - 1
)

// ErrLiveVersion is returned by RestoreLive for intact data that another
// version of the live screen format wrote. Damaged data gives another error.
var ErrLiveVersion = errors.New("unsupported live screen version")

var (
	errInvalidLive = errors.New("invalid live screen")
	liveChecksum   = crc32.MakeTable(crc32.Castagnoli)
)

// MarshalLive encodes everything that decides how s looks and how it reacts to
// the next byte, so that RestoreLive can continue it in another process. It
// changes nothing in s. Like Snapshot, it must be serialized with Write, Resize
// and host mutations, and must not be called from a callback of s.
//
// Not encoded:
//   - history rows: see below;
//   - images: placements, stored uploads and unfinished uploads are lost, see
//     HasUnsavedImages;
//   - callbacks and pending damage.
//
// Losing images can change the text layout. A command that continues or refers
// to a lost image may answer differently and does not move the cursor or scroll
// as it would have. Later text then lands elsewhere, and the history and row IDs
// stay different from those of the saved screen. An unfinished image command is
// kept, and the bytes around image commands are parsed as before.
//
// Capture the live state and the history together: call MarshalLive and
// History().SealAndView under the same lock, with no Write, Resize or other
// mutation in between. The views are immutable and can be encoded with
// MarshalSealedHistory after the lock is released. Rows that scroll between the
// two captures are lost without an error when the history is captured first.
//
// The history codec cannot hold a page of more than 1,920,000 cells: a page of
// 256 rows wider than 7,500 columns cannot be saved.
//
// The result holds what programs printed. It is meant for a reader built with
// the same version of this library, not for long-term storage.
func (s *Screen) MarshalLive() ([]byte, error) {
	if s == nil || s.buffer == nil || !s.validLive() {
		return nil, fmt.Errorf("marshal live screen: %w", errInvalidLive)
	}
	c := &liveCodec{data: make([]byte, liveHeaderBytes, liveHeaderBytes+s.liveSizeHint())}
	c.screen(s)
	if c.failed {
		return nil, fmt.Errorf("marshal live screen: %w", errInvalidLive)
	}
	body := c.data[liveHeaderBytes:]
	copy(c.data, liveMagic)
	binary.BigEndian.PutUint32(c.data[4:], liveVersion)
	binary.BigEndian.PutUint64(c.data[8:], uint64(len(body)))
	binary.BigEndian.PutUint32(c.data[16:], crc32.Checksum(body, liveChecksum))
	return c.data, nil
}

// HasUnsavedImages reports whether MarshalLive would lose image state, on the
// primary or alternate screen: a placement, on screen or in the scrollback, a
// stored upload, or an unfinished upload. It is cheap and changes nothing; it
// must be serialized with Write like MarshalLive.
func (s *Screen) HasUnsavedImages() bool {
	if s == nil {
		return false
	}
	// kittyPendingDisplay holds the controls of a displayed upload, which the
	// next display command obeys.
	if s.kittyPendingDisplay != nil || s.graphics.holdsImages() {
		return true
	}
	a := s.alternate
	return a != nil && (a.kittyPendingDisplay != nil || a.graphics.holdsImages())
}

func (g *screenGraphicsState) holdsImages() bool {
	if g == nil || g.scene == nil {
		return false
	}
	usage := g.scene.Usage()
	return usage.Assets != 0 || usage.Placements != 0 || g.kitty.HasPendingUpload()
}

// RestoreLive returns a new screen in the state that MarshalLive encoded. The
// rows of the history views are appended to its history, oldest first, with
// their row IDs and bounds, within config. To save and restore a whole history,
// pass the views that UnmarshalHistory returns for each blob of
// MarshalSealedHistory, the tail included: it carries the next row ID of the
// history. The views and data must come from one capture, see MarshalLive.
//
// History().Erasures reports the value of the saved screen: restoring is not an
// erase, and an erase before the save stays visible. History().NextRowID is the
// larger of the saved value and that of the views. Both are restored whatever the
// config and the views, which decide only which rows are kept.
//
// The restored screen always has a History. With a zero config it is disabled,
// as with NewScreenWithHistory, and no row of the views is kept; SetLimits can
// enable it later. This also applies to a screen saved from NewScreen, whose
// History was nil.
//
// The row IDs of the views must be those of the saved screen: distinct, and
// neither on its grid nor still to be allocated by it. Otherwise RestoreLive
// fails. The cells of the views are shared, not copied, and the views stay
// valid.
//
// The cost of a row against a byte limit depends on how rows are grouped into
// pages. A history saved through SealAndView, as above, keeps the same pages on
// both sides. Views that hold an unsealed tail do not: later evictions under a
// byte limit can then differ by a few rows.
//
// Callbacks are nil: set them before writing. Nothing is sent or called while
// restoring, and the pending damage is a full redraw. When two screens parse the
// same output, such as the saved one and the restored one, set OnResponse and
// the other callbacks with side effects on only one of them, or programs get two
// answers.
//
// It returns an error wrapping ErrLiveVersion for data of another format
// version.
func RestoreLive(data []byte, config HistoryConfig, history ...HistoryView) (*Screen, error) {
	invalid := func() (*Screen, error) { return nil, fmt.Errorf("restore live screen: %w", errInvalidLive) }
	if err := config.Validate(); err != nil {
		return nil, fmt.Errorf("restore live screen: %w", err)
	}
	if len(data) < liveHeaderBytes || string(data[:4]) != liveMagic ||
		binary.BigEndian.Uint64(data[8:]) != uint64(len(data)-liveHeaderBytes) ||
		binary.BigEndian.Uint32(data[16:]) != crc32.Checksum(data[liveHeaderBytes:], liveChecksum) {
		return invalid()
	}
	if binary.BigEndian.Uint32(data[4:]) != liveVersion {
		return nil, fmt.Errorf("restore live screen: %w", ErrLiveVersion)
	}
	s := &Screen{damageGeneration: 1}
	c := &liveCodec{data: data[liveHeaderBytes:], decoding: true}
	c.screen(s)
	if c.failed || len(c.data) != 0 || !s.validLive() {
		return invalid()
	}
	if config.MaxRows == 0 && config.MaxBytes == 0 {
		s.history = NewHistory(config)
		for _, view := range history {
			next := view.NextRowID()
			if next > maxLiveRowID {
				return invalid()
			}
			s.history.nextRowID = max(s.history.nextRowID, next)
		}
	} else {
		restored, ok := s.restoreLiveHistory(config, history)
		if !ok {
			return invalid()
		}
		s.history = restored
	}
	s.history.erasures = c.erasures
	s.history.nextRowID = max(s.history.nextRowID, c.historyNext)
	s.fullRedraw()
	return s, nil
}

// restoreLiveHistory builds the history of a restored screen. Row IDs must not
// collide with each other, with a live row, or with one s will allocate: s
// would panic when that row scrolls into history.
func (s *Screen) restoreLiveHistory(config HistoryConfig, views []HistoryView) (*History, bool) {
	var ids rowIDSet
	for _, b := range s.liveBuffers() {
		for _, id := range b.rowIDs {
			ids.collect(id)
		}
	}
	var chunks []HistoryView
	next := RowID(1)
	for _, view := range views {
		for _, chunk := range view.chunks {
			if chunk == nil || chunk.page == nil || chunk.len() == 0 || chunk.len() != len(chunk.rowIDs) {
				return nil, false
			}
			for _, id := range chunk.rowIDs {
				if id == 0 || id > s.nextRowID {
					return nil, false
				}
				ids.collect(id)
			}
			frame, err := chunk.page.readFrame(false)
			if err != nil {
				return nil, false
			}
			// A new page marked as viewed: the history then never recycles cells
			// that the caller can still read, and the caller's page is not written.
			shared := *chunk
			shared.page = newSealedPage(frame)
			shared.page.viewed = true
			chunks = append(chunks, HistoryView{chunks: []*HistoryChunk{&shared}, nextRowID: 1})
		}
		if view.nextRowID > maxLiveRowID {
			return nil, false
		}
		next = max(next, view.NextRowID())
	}
	if !ids.commit() {
		return nil, false
	}
	return restoreHistoryViews(config, chunks, HistoryView{nextRowID: next}), true
}

// liveBuffers returns the active buffer and, on the alternate screen, the
// primary one.
func (s *Screen) liveBuffers() []*buffer {
	if s.alternate == nil {
		return []*buffer{s.buffer}
	}
	return []*buffer{s.buffer, s.alternate.buffer}
}

func (s *Screen) liveSizeHint() int {
	cells := s.frame.Width * s.frame.Height
	return 1024 + len(s.escapeBuf) + len(s.terminalTitle) +
		len(s.liveBuffers())*(cells*historyStoredCellBytes+s.frame.Height*historyRowBytes+1024)
}

// liveCodec writes or reads the body of a live screen. One walk over the fields
// serves both directions, so that they cannot disagree.
type liveCodec struct {
	data     []byte
	decoding bool
	failed   bool
	// erasures and historyNext are the decoded state of the history, which is
	// built later.
	erasures    uint64
	historyNext RowID
}

// take consumes n bytes while decoding, or returns nil and fails.
func (c *liveCodec) take(n int) []byte {
	if c.failed || n < 0 || n > len(c.data) {
		c.failed = true
		return nil
	}
	out := c.data[:n]
	c.data = c.data[n:]
	return out
}

func (c *liveCodec) byte(v *byte) {
	if !c.decoding {
		c.data = append(c.data, *v)
	} else if b := c.take(1); b != nil {
		*v = b[0]
	}
}

func (c *liveCodec) bool(v *bool) {
	var b byte
	if *v {
		b = 1
	}
	c.byte(&b)
	if c.decoding {
		c.failed = c.failed || b > 1
		*v = b == 1
	}
}

func (c *liveCodec) uint64(v *uint64) {
	if !c.decoding {
		c.data = binary.BigEndian.AppendUint64(c.data, *v)
	} else if b := c.take(8); b != nil {
		*v = binary.BigEndian.Uint64(b)
	}
}

func (c *liveCodec) int(v *int) {
	raw := uint64(int64(*v))
	c.uint64(&raw)
	if c.decoding {
		value, ok := historyInt(raw)
		c.failed = c.failed || !ok
		*v = value
	}
}

// bytes codes a length-prefixed string of at most limit bytes. The decoded
// slice is a copy.
func (c *liveCodec) bytes(v *[]byte, limit int) {
	size := len(*v)
	c.int(&size)
	if !c.decoding {
		c.data = append(c.data, *v...)
		return
	}
	if size > limit {
		c.failed = true
	}
	if b := c.take(size); len(b) != 0 {
		*v = append([]byte(nil), b...)
	}
}

func (c *liveCodec) rgb(v *renderer.RGB) {
	c.byte(&v.R)
	c.byte(&v.G)
	c.byte(&v.B)
}

// style codes a pen as it is, inactive fields included.
func (c *liveCodec) style(v *renderer.Style) {
	c.bool(&v.Bold)
	c.bool(&v.Italic)
	c.bool(&v.Inverse)
	attrs := int(v.Attrs)
	c.int(&attrs)
	c.int(&v.Foreground)
	c.int(&v.Background)
	c.bool(&v.HasForegroundRGB)
	c.rgb(&v.ForegroundRGB)
	c.bool(&v.HasBackgroundRGB)
	c.rgb(&v.BackgroundRGB)
	underline := byte(v.UnderlineStyle)
	c.byte(&underline)
	c.bool(&v.HasUnderlineColor)
	c.int(&v.UnderlineColor)
	c.bool(&v.HasUnderlineColorRGB)
	c.rgb(&v.UnderlineColorRGB)
	if c.decoding {
		v.Attrs, v.UnderlineStyle = renderer.StyleAttrs(attrs), renderer.UnderlineStyle(underline)
		c.failed = c.failed || int(v.Attrs) != attrs
	}
}

func (c *liveCodec) cursor(v *cursorState) {
	c.int(&v.row)
	c.int(&v.col)
	c.style(&v.style)
	c.bool(&v.originMode)
	c.bool(&v.insertMode)
	c.bool(&v.autoWrapMode)
	c.byte(&v.charsets[0])
	c.byte(&v.charsets[1])
	c.bool(&v.shiftOut)
	c.bool(&v.saved)
	c.bool(&v.pendingWrap)
}

func (c *liveCodec) keyboard(v *kittyKeyboardStack) {
	size := len(*v)
	c.int(&size)
	if c.decoding {
		if size < 0 || size > maxKittyKeyboardStack {
			c.failed = true
			return
		}
		if size > 0 {
			*v = make(kittyKeyboardStack, size)
		}
	}
	for i := range *v {
		c.int(&(*v)[i])
	}
}

// buffer codes the rows of *v, which decoding creates.
func (c *liveCodec) buffer(v **buffer, width, height int) {
	perBlob := min(maxHistoryChunkRows, max(maxHistoryCells/max(width, 1), 1))
	if !c.decoding {
		b := *v
		for start := 0; start < height && !c.failed; start += perBlob {
			count := min(perBlob, height-start)
			chunk := &HistoryChunk{
				page: newSealedPage(b.frame), start: start, count: count, width: width,
				bounds: b.boundaries[start : start+count], rowIDs: b.rowIDs[start : start+count],
			}
			blob, err := MarshalHistory(HistoryView{chunks: []*HistoryChunk{chunk}, rows: count})
			if err != nil {
				c.failed = true
				return
			}
			c.bytes(&blob, len(blob))
		}
		return
	}
	// Every row is read before the grid is allocated, so that the data bounds
	// the allocation.
	var chunks []*HistoryChunk
	for rows := 0; rows < height; {
		var blob []byte
		c.bytes(&blob, len(c.data))
		if c.failed {
			return
		}
		// One pass: parseHistory checks every count against the length of the
		// blob before it allocates, so UnmarshalHistory's first pass adds nothing.
		view, _, ok := parseHistory(blob, true)
		if !ok || len(view.chunks) != 1 || view.chunks[0].width != width || view.rows > height-rows {
			c.failed = true
			return
		}
		chunks = append(chunks, view.chunks[0])
		rows += view.rows
	}
	b := &buffer{boundaries: make([]LineBound, 0, height), rowIDs: make([]RowID, 0, height)}
	if len(chunks) == 1 {
		b.frame = chunks[0].page.frame // already the whole grid
	} else {
		b.frame = renderer.NewFrame(width, height)
	}
	for _, chunk := range chunks {
		if len(chunks) > 1 {
			y := len(b.rowIDs)
			for row := range chunk.len() {
				for x := range width {
					b.frame.Set(x, y+row, chunk.page.frame.Cell(x, row))
				}
			}
		}
		b.boundaries = append(b.boundaries, chunk.bounds...)
		b.rowIDs = append(b.rowIDs, chunk.rowIDs...)
	}
	*v = b
}

// screen codes every saved field of s. A new field of Screen, screenState,
// cursorState or buffer belongs here or in the list of omitted fields of
// TestLiveScreenFieldsAreAccountedFor.
func (c *liveCodec) screen(s *Screen) {
	width, height := s.geometry.Cols, s.geometry.Rows
	c.int(&width)
	c.int(&height)
	c.int(&s.geometry.PixelWidth)
	c.int(&s.geometry.PixelHeight)
	if c.failed || width < 0 || width > maxLiveColumns || height < 0 {
		c.failed = true
		return
	}
	s.geometry.Cols, s.geometry.Rows = width, height

	next := uint64(s.nextRowID)
	c.uint64(&next)
	s.nextRowID = RowID(next)

	c.buffer(&s.buffer, width, height)
	alternate := s.alternate != nil
	c.bool(&alternate)
	if c.failed {
		return
	}
	s.frame = s.buffer.frame

	c.int(&s.Row)
	c.int(&s.Col)
	c.style(&s.Style)
	c.int(&s.scrollTop)
	c.int(&s.scrollBottom)
	c.cursor(&s.savedCursor)
	c.keyboard(&s.kittyKeyboard)
	c.bool(&s.originMode)
	c.bool(&s.insertMode)
	c.byte(&s.charsets[0])
	c.byte(&s.charsets[1])
	c.bool(&s.shiftOut)

	if alternate {
		if c.decoding {
			s.alternate = &screenState{}
		}
		state := s.alternate
		c.buffer(&state.buffer, width, height)
		c.int(&state.row)
		c.int(&state.col)
		c.bool(&state.pendingWrap)
		c.style(&state.style)
		c.int(&state.scrollTop)
		c.int(&state.scrollBottom)
		c.cursor(&state.savedCursor)
		c.keyboard(&state.kittyKeyboard)
		c.bool(&state.originMode)
		c.bool(&state.insertMode)
		c.byte(&state.charsets[0])
		c.byte(&state.charsets[1])
		c.bool(&state.shiftOut)
	}

	c.bool(&s.autoWrapMode)
	c.bool(&s.applicationCursorMode)
	c.bool(&s.cursorVisible)
	c.int(&s.cursorStyle)
	c.bool(&s.cursorStyleSet)
	c.int(&s.mouseMode)
	c.bool(&s.mouseSGR)
	c.bool(&s.bracketedPaste)
	c.bool(&s.syncUpdateActive)
	c.int(&s.progressState)
	c.rgb(&s.defaultFG)
	c.rgb(&s.defaultBG)
	c.bool(&s.defaultColorsKnown)
	c.bool(&s.colorSchemeMode)
	c.bool(&s.colorSchemeLight)
	c.bool(&s.colorSchemeSet)

	last := int(s.lastPrinted)
	c.int(&last)
	title := []byte(s.terminalTitle)
	c.bytes(&title, maxEscapeBufferLen)
	c.bytes(&s.escapeBuf, maxKittyEscapeBufferLen)
	c.byte(&s.discard)
	// The state of the history that its rows and config do not carry: the next
	// row ID is in the views too, but a disabled history has no rows.
	erasures, historyNext := s.history.Erasures(), uint64(s.history.NextRowID())
	c.uint64(&erasures)
	c.uint64(&historyNext)
	c.erasures, c.historyNext = erasures, RowID(historyNext)
	if c.decoding {
		c.failed = c.failed || historyNext == 0 || historyNext > uint64(maxLiveRowID)
		c.failed = c.failed || int(rune(last)) != last
		s.lastPrinted = rune(last)
		s.terminalTitle = string(title)
	}
}

// validLive reports whether s is consistent: no later use of a screen that
// passes can reach outside its grid or reuse a row ID.
func (s *Screen) validLive() bool {
	width, height := s.frame.Width, s.frame.Height
	if width > maxLiveColumns || s.geometry.Cols != width || s.geometry.Rows != height || s.nextRowID > maxLiveRowID || s.history.NextRowID() > maxLiveRowID {
		return false
	}
	var ids rowIDSet
	for _, b := range s.liveBuffers() {
		if b == nil || b.frame.Width != width || b.frame.Height != height || len(b.boundaries) != height || len(b.rowIDs) != height {
			return false
		}
		for y, id := range b.rowIDs {
			if id == 0 || id > s.nextRowID {
				return false
			}
			ids.collect(id)
			// A continuation cell is the right half of the wide cell before it.
			for x := range width {
				if b.frame.IsContinuation(x, y) && (x == 0 || b.frame.IsContinuation(x-1, y) || renderer.RuneWidth(b.frame.Cell(x-1, y).Rune) != 2) {
					return false
				}
			}
		}
	}
	if !ids.commit() {
		return false
	}

	lastRow := max(height-1, 0)
	position := func(row, col int) bool { return row >= 0 && row <= lastRow && col >= 0 && col <= width }
	// The bottom margin of a primary screen kept behind a collapsed grid is -1.
	region := func(top, bottom int) bool { return top >= 0 && top <= lastRow && bottom >= -1 && bottom <= lastRow }
	pen := func(style renderer.Style) bool { return style.UnderlineStyle <= renderer.UnderlineDashed }
	saved := func(c cursorState) bool {
		return c.row >= 0 && c.row <= maxLiveSavedPosition && c.col >= 0 && c.col <= maxLiveSavedPosition && pen(c.style)
	}
	keyboard := func(k kittyKeyboardStack) bool {
		if len(k) > maxKittyKeyboardStack {
			return false
		}
		for _, flags := range k {
			if flags < 0 || flags&^kittyKeyboardFlagMask != 0 {
				return false
			}
		}
		return true
	}
	if !position(s.Row, s.Col) || !region(s.scrollTop, s.scrollBottom) || !pen(s.Style) || !saved(s.savedCursor) || !keyboard(s.kittyKeyboard) {
		return false
	}
	if a := s.alternate; a != nil && (!position(a.row, a.col) || !region(a.scrollTop, a.scrollBottom) || !pen(a.style) || !saved(a.savedCursor) || !keyboard(a.kittyKeyboard)) {
		return false
	}
	switch s.mouseMode {
	case 0, 1000, 1002, 1003:
	default:
		return false
	}
	if s.cursorStyle < 0 || s.cursorStyle > 6 || s.progressState < progressStateClear || s.progressState > progressStatePaused ||
		!utf8.ValidRune(s.lastPrinted) || len(s.terminalTitle) > maxEscapeBufferLen {
		return false
	}
	return s.validLiveParser()
}

// validLiveParser checks what Write keeps between calls: nothing, an unfinished
// escape sequence or character, or the kind of an ignored sequence.
func (s *Screen) validLiveParser() bool {
	switch s.discard {
	case 0:
	case '[', ']', 'P', '_', '^', 'X', 'G':
		return len(s.escapeBuf) == 0
	default:
		return false
	}
	switch {
	case len(s.escapeBuf) == 0:
		return true
	case s.escapeBuf[0] != 0x1b:
		return len(s.escapeBuf) < utf8.UTFMax && !utf8.FullRune(s.escapeBuf)
	case isKittyEscapePrefix(s.escapeBuf):
		return len(s.escapeBuf) <= maxKittyEscapeBufferLen
	default:
		return len(s.escapeBuf) <= maxEscapeBufferLen
	}
}
