package vt

import (
	"encoding/binary"
	"fmt"
	"hash/crc32"
	"os"
	"reflect"
	"runtime"
	"slices"
	"strings"
	"testing"

	renderer "bnema.dev/libnefer/vt/core"
	"github.com/stretchr/testify/require"
)

// liveOmitted lists the fields MarshalLive leaves out, with the reason. Every
// other field must survive a save and restore.
var liveOmitted = map[reflect.Type]map[string]string{
	reflect.TypeFor[Screen](): {
		"frame":                  "alias of buffer.frame",
		"OnLineEvicted":          "callback, set by the caller",
		"OnResponse":             "callback, set by the caller",
		"OnBell":                 "callback, set by the caller",
		"OnNotify":               "callback, set by the caller",
		"OnProgress":             "callback, set by the caller",
		"OnClipboard":            "callback, set by the caller",
		"history":                "rows go through the history codec; erasures is coded on its own",
		"damage":                 "a restored screen is a full redraw",
		"damageGeneration":       "a restored screen is a full redraw",
		"damageSaturated":        "a restored screen is a full redraw",
		"damageFullRedrawSticky": "a restored screen is a full redraw",
		"combineBuf":             "scratch of Write",
		"evictScratch":           "scratch of eviction",
		"csiScratch":             "scratch of the CSI parser",
		"sgrScratch":             "scratch of the SGR parser",
		"graphics":               "images are not saved",
		"kittyPendingDisplay":    "images are not saved",
	},
	reflect.TypeFor[screenState](): {
		"graphics":            "images are not saved",
		"kittyPendingDisplay": "images are not saved",
	},
	reflect.TypeFor[cursorState](): {},
	reflect.TypeFor[buffer]():      {},
	reflect.TypeFor[History](): {
		"maxRows":           "from the config of RestoreLive",
		"rowCeiling":        "from the config of RestoreLive",
		"maxBytes":          "from the config of RestoreLive",
		"byteCeiling":       "from the config of RestoreLive",
		"chunkRows":         "from the config of RestoreLive",
		"chunks":            "rebuilt from the views",
		"tail":              "rebuilt from the views",
		"tailCells":         "rebuilt from the views",
		"tailBounds":        "rebuilt from the views",
		"tailIDs":           "rebuilt from the views",
		"tailBytes":         "accounting, rebuilt with the rows",
		"tailPageWidth":     "accounting, rebuilt with the rows",
		"tailPageRows":      "accounting, rebuilt with the rows",
		"tailPageStyles":    "accounting, rebuilt with the rows",
		"tailPagePayloads":  "accounting, rebuilt with the rows",
		"rows":              "accounting, rebuilt with the rows",
		"cells":             "accounting, rebuilt with the rows",
		"logicalBytes":      "accounting, rebuilt with the rows",
		"cachedTail":        "cache",
		"styleScratch":      "scratch",
		"payloadScratch":    "scratch",
		"styleRowScratch":   "scratch",
		"compressionCursor": "idle compression restarts from the oldest page",
		"privateHead":       "eviction optimization",
		"spare":             "eviction optimization",
	},
	reflect.TypeFor[screenGraphicsState](): {
		"scene": "images are not saved",
		"kitty": "images are not saved",
	},
}

// liveSaved lists the fields liveCodec codes.
var liveSaved = map[reflect.Type][]string{
	reflect.TypeFor[Screen](): {
		"Row", "Col", "Style", "buffer", "nextRowID", "geometry", "defaultFG", "defaultBG", "defaultColorsKnown",
		"terminalTitle", "escapeBuf", "discard", "scrollTop", "scrollBottom", "savedCursor", "alternate",
		"syncUpdateActive", "progressState", "cursorVisible", "cursorStyle", "cursorStyleSet", "mouseMode", "mouseSGR",
		"bracketedPaste", "kittyKeyboard", "originMode", "insertMode", "autoWrapMode", "applicationCursorMode",
		"colorSchemeMode", "colorSchemeLight", "colorSchemeSet", "charsets", "shiftOut", "lastPrinted",
	},
	reflect.TypeFor[screenState](): {
		"buffer", "row", "col", "pendingWrap", "style", "scrollTop", "scrollBottom", "savedCursor", "originMode",
		"insertMode", "kittyKeyboard", "charsets", "shiftOut",
	},
	reflect.TypeFor[cursorState](): {
		"row", "col", "style", "originMode", "insertMode", "autoWrapMode", "charsets", "shiftOut", "saved", "pendingWrap",
	},
	reflect.TypeFor[buffer]():              {"frame", "boundaries", "rowIDs"},
	reflect.TypeFor[History]():             {"erasures", "nextRowID"},
	reflect.TypeFor[screenGraphicsState](): {},
}

func TestLiveScreenFieldsAreAccountedFor(t *testing.T) {
	for typ, omitted := range liveOmitted {
		t.Run(typ.Name(), func(t *testing.T) {
			var fields []string
			for i := range typ.NumField() {
				fields = append(fields, typ.Field(i).Name)
			}
			accounted := slices.Clone(liveSaved[typ])
			for name, reason := range omitted {
				require.NotEmpty(t, reason, name)
				require.NotContains(t, liveSaved[typ], name)
				accounted = append(accounted, name)
			}
			require.ElementsMatch(t, fields, accounted, "save a new field in screen_live.go, or list why it is left out")
		})
	}
}

// requireNoZeroField fails when a saved field, at any depth, holds its zero
// value: a round trip of such a screen would not show that it is saved.
func requireNoZeroField(t *testing.T, path string, v reflect.Value) {
	t.Helper()
	switch v.Kind() {
	case reflect.Pointer:
		require.False(t, v.IsNil(), path)
		requireNoZeroField(t, path, v.Elem())
	case reflect.Struct:
		if v.Type() == reflect.TypeFor[renderer.Frame]() {
			return
		}
		for i := range v.NumField() {
			name := v.Type().Field(i).Name
			// discard excludes escapeBuf, so it is checked on its own.
			if _, omitted := liveOmitted[v.Type()][name]; !omitted && name != "discard" {
				requireNoZeroField(t, path+"."+name, v.Field(i))
			}
		}
	default:
		require.False(t, v.IsZero(), "%s is zero: set it here", path)
	}
}

// liveEveryFieldScreen returns a screen whose saved fields all differ from
// zero, but discard, which excludes escapeBuf.
func liveEveryFieldScreen() *Screen {
	rgb := renderer.RGB{R: 1, G: 2, B: 3}
	pen := renderer.Style{
		Bold: true, Italic: true, Inverse: true, Attrs: renderer.AttrDim, Foreground: 4, Background: 5,
		HasForegroundRGB: true, ForegroundRGB: rgb, HasBackgroundRGB: true, BackgroundRGB: rgb,
		UnderlineStyle: renderer.UnderlineCurly, HasUnderlineColor: true, UnderlineColor: 6,
		HasUnderlineColorRGB: true, UnderlineColorRGB: rgb,
	}
	saved := cursorState{
		row: 1, col: 2, style: pen, originMode: true, insertMode: true, autoWrapMode: true,
		charsets: [2]byte{'0', 'B'}, shiftOut: true, saved: true, pendingWrap: true,
	}
	s := NewScreen(6, 3)
	s.Write([]byte("abcdefg\x1b[?1049h界界界界"))
	s.geometry.PixelWidth, s.geometry.PixelHeight = 60, 90
	s.Row, s.Col, s.Style, s.savedCursor = 1, 2, pen, saved
	s.scrollTop, s.scrollBottom = 1, 2
	s.kittyKeyboard = kittyKeyboardStack{1, 3}
	s.originMode, s.insertMode, s.charsets, s.shiftOut = true, true, [2]byte{'0', 'B'}, true
	a := s.alternate
	a.row, a.col, a.pendingWrap, a.style, a.savedCursor = 2, 6, true, pen, saved
	a.scrollTop, a.scrollBottom = 1, 2
	a.kittyKeyboard = kittyKeyboardStack{5}
	a.originMode, a.insertMode, a.charsets, a.shiftOut = true, true, [2]byte{'B', '0'}, true
	s.autoWrapMode, s.applicationCursorMode, s.cursorVisible = true, true, true
	s.cursorStyle, s.cursorStyleSet, s.mouseMode, s.mouseSGR = 5, true, 1003, true
	s.bracketedPaste, s.syncUpdateActive, s.progressState = true, true, progressStatePaused
	s.defaultFG, s.defaultBG, s.defaultColorsKnown = rgb, rgb, true
	s.colorSchemeMode, s.colorSchemeLight, s.colorSchemeSet = true, true, true
	s.lastPrinted, s.terminalTitle, s.escapeBuf = 'z', "title", []byte("\x1b[3")
	s.history = NewHistory(HistoryConfig{})
	s.history.erasures, s.history.nextRowID = 2, 9
	return s
}

func TestRestoreLiveKeepsEveryField(t *testing.T) {
	s := liveEveryFieldScreen()
	requireNoZeroField(t, "Screen", reflect.ValueOf(s))
	liveRestore(t, s)

	// The kind of an ignored sequence excludes an unfinished one.
	s.escapeBuf, s.discard = nil, ']'
	liveRestore(t, s)
}

// liveDump describes every saved field of a screen, its history and nothing
// else, one line each.
func liveDump(s *Screen) []string {
	var out []string
	var walk func(prefix string, v reflect.Value)
	walk = func(prefix string, v reflect.Value) {
		for i := range v.NumField() {
			name := v.Type().Field(i).Name
			if _, omitted := liveOmitted[v.Type()][name]; omitted {
				continue
			}
			field := v.Field(i)
			switch name {
			case "buffer", "alternate":
				if field.IsNil() {
					out = append(out, prefix+name+" nil")
					continue
				}
				if name == "alternate" {
					walk(prefix+name+".", field.Elem())
				}
			default:
				out = append(out, fmt.Sprintf("%s%s=%v", prefix, name, field))
			}
		}
	}
	walk("", reflect.ValueOf(s).Elem())
	for i, b := range s.liveBuffers() {
		for y := range b.frame.Height {
			out = append(out, fmt.Sprintf("buffer%d row %d id=%d %+v %+v", i, y, b.rowIDs[y], b.boundaries[y], b.frame.Row(y)))
		}
	}
	out = append(out, fmt.Sprintf("erasures=%d next=%d", s.history.Erasures(), s.history.NextRowID()))
	// A disabled history and none are the same: a restored screen always has one.
	if h := s.history; h != nil && (h.Cap() != 0 || h.ByteCap() != 0) {
		view := h.View()
		out = append(out, fmt.Sprintf("history len=%d next=%d bytes=%d", view.Len(), h.NextRowID(), h.LogicalBytes()))
		for y := range view.Len() {
			out = append(out, fmt.Sprintf("history row %d id=%d %+v %+v", y, view.RowID(y), view.Bound(y), view.Row(y)))
		}
	}
	return out
}

// liveHistoryViews saves and reloads the history of s as another process would.
// It seals a copy of the view, so s itself is left as it was.
func liveHistoryViews(t testing.TB, s *Screen) []HistoryView {
	t.Helper()
	if s.history == nil {
		return nil
	}
	sealed, tail, err := MarshalSealedHistory(s.history.View())
	require.NoError(t, err)
	var views []HistoryView
	for _, blob := range append(sealed, tail) {
		view, err := UnmarshalHistory(blob)
		require.NoError(t, err)
		views = append(views, view)
	}
	return views
}

func liveRestore(t testing.TB, s *Screen) *Screen {
	t.Helper()
	before := liveDump(s)
	data, err := s.MarshalLive()
	require.NoError(t, err)
	require.Equal(t, before, liveDump(s), "MarshalLive changed the screen")
	var config HistoryConfig
	if s.history != nil {
		config = s.history.Limits()
	}
	restored, err := RestoreLive(data, config, liveHistoryViews(t, s)...)
	require.NoError(t, err)
	require.Equal(t, before, liveDump(restored))
	require.Equal(t, []renderer.Damage{renderer.FullRedraw()}, restored.Damage())
	return restored
}

// liveStep is output of the program, or an action of the host when data is nil.
type liveStep struct {
	data string
	host func(*Screen)
}

func liveOut(data string) liveStep { return liveStep{data: data} }

func liveResize(width, height int) liveStep {
	return liveStep{host: func(s *Screen) { s.Resize(width, height) }}
}

func liveLength(steps []liveStep) int {
	n := 0
	for _, step := range steps {
		n += len(step.data)
	}
	return n
}

// liveRecord sets every callback of s to append to calls while on is set.
func liveRecord(s *Screen, on *bool, calls *[]string) {
	add := func(format string, args ...any) {
		if *on {
			*calls = append(*calls, fmt.Sprintf(format, args...))
		}
	}
	s.OnResponse = func(b []byte) { add("response %q", b) }
	s.OnBell = func() { add("bell") }
	s.OnNotify = func(title, body string) { add("notify %q %q", title, body) }
	s.OnProgress = func(errored bool) { add("progress %t", errored) }
	s.OnClipboard = func(b64 string) { add("clipboard %q", b64) }
	s.OnLineEvicted = func(row []renderer.Cell) { add("evicted %+v", row) }
}

// checkLiveCut compares a screen saved and restored after cut bytes with one
// that was not: state, history, and the callbacks and damage after the cut. The
// write holding the cut is split in two for both. A host action at the cut
// happens after it, or before it when hostFirst is set. It returns the callbacks.
// Both histories are sealed at the cut, as MarshalLive asks of the caller.
func checkLiveCut(t testing.TB, newScreen func() *Screen, steps []liveStep, cut int, hostFirst bool) []string {
	t.Helper()
	var calls [2][]string
	screens := [2]*Screen{newScreen(), newScreen()}
	done, offset := false, 0
	liveRecord(screens[0], &done, &calls[0])
	liveRecord(screens[1], &done, &calls[1])
	each := func(f func(*Screen)) {
		f(screens[0])
		f(screens[1])
	}
	save := func() {
		for _, s := range screens {
			if s.history != nil {
				s.history.SealAndView()
			}
		}
		screens[1] = liveRestore(t, screens[1])
		liveRecord(screens[1], &done, &calls[1])
		each((*Screen).ClearDamage)
		done = true
	}
	for _, step := range steps {
		if step.host != nil {
			if !done && offset == cut && !hostFirst {
				save()
			}
			each(step.host)
			continue
		}
		data := step.data
		if !done && (cut < offset+len(data) || cut == offset && !hostFirst) {
			if n := cut - offset; n > 0 {
				each(func(s *Screen) { s.Write([]byte(data[:n])) })
				data = data[n:]
				offset = cut
			}
			save()
		}
		each(func(s *Screen) { s.Write([]byte(data)) })
		offset += len(data)
	}
	if !done {
		save()
	}
	require.Equal(t, liveDump(screens[0]), liveDump(screens[1]), "cut at byte %d", cut)
	require.Equal(t, calls[0], calls[1], "cut at byte %d", cut)
	require.Equal(t, screens[0].Damage(), screens[1].Damage(), "cut at byte %d", cut)
	return calls[0]
}

func liveScreen(width, height int, config HistoryConfig) func() *Screen {
	return func() *Screen { return NewScreenWithHistory(width, height, config) }
}

// liveQueries makes the state answer, so that responses depend on it.
const liveQueries = "\x1b[6n\x1b[?6n\x1b[?1$p\x1b[?6$p\x1b[?7$p\x1b[4$p\x1b[?2026$p\x1b[?2031$p\x1b[?996n\x1b[?u\x1b]10;?\x07\x1b]11;?\x1b\\\x1b[14t\x1b[16t\x1b[c"

func TestRestoreLiveContinuesEveryCut(t *testing.T) {
	small := HistoryConfig{MaxRows: 6, ChunkRows: 4}
	host := func(f func(*Screen)) liveStep { return liveStep{host: f} }
	tests := []struct {
		name          string
		width, height int
		config        HistoryConfig
		steps         []liveStep
	}{
		{"text, wrap and history", 8, 3, small, []liveStep{liveOut("one two three four\r\nfive\r\nsix\r\nseven\r\neight\r\n" + liveQueries)}},
		{"pending wrap", 4, 2, small, []liveStep{liveOut("abcd"), liveOut("e\x1b[2;4Hfg" + liveQueries)}},
		{"pen", 12, 3, small, []liveStep{liveOut("\x1b[1;2;3;4:3;5;7;9;38;2;1;2;3;48;5;200;58;2;4;5;6mab\x1b[39;49;59mc\x1b[41m\x1b[K\x1b[38;5;99999md\x1b[58;5;3m\x1b[2J e" + liveQueries)}},
		{"saved cursor", 10, 4, small, []liveStep{liveOut("\x1b[2;3H\x1b[31m\x1b(0\x1b7\x1b[m\x1b(Bxx\x1b[4;5Hy\x1b8qq\x1b[s\x1b[1;1H\x1b[uz" + liveQueries)}},
		{"scroll region and modes", 10, 5, small, []liveStep{liveOut("1\r\n2\r\n3\r\n4\r\n5\x1b[2;4r\x1b[?6h\x1b[3;1Ha\n\nb\x1b[4h\x1b[1;1Hins\x1b[4l\x1b[?7lzzzzzzzzzzzzzz\x1b[?7h\x1bM\x1bM\x1bM\x1b[L\x1b[2S\x1b[T\x1b[!pq" + liveQueries)}},
		{"reporting modes", 10, 3, small, []liveStep{liveOut("\x1b[?1h\x1b[?25l\x1b[5 q\x1b[?1002h\x1b[?1006h\x1b[?2004h\x1b[?2026h\x1b[?2031h" + liveQueries + "\x1b[?1002l\x1b[?1000h")}},
		{"keyboard stacks", 10, 3, small, []liveStep{liveOut("\x1b[>1u\x1b[>5u\x1b[?1049h\x1b[?u\x1b[>8u\x1b[=2;2u\x1b[?u\x1b[?1049l\x1b[?u\x1b[<u\x1b[?u\x1b[<9u\x1b[?u")}},
		{"charsets", 12, 3, small, []liveStep{liveOut("\x1b)0a\x0eqqq\x0fq\x1b(0lqk\x1b(Bx\x0elqk\x1b[?1049h\x0fq\x1b[?1049lq")}},
		{"repeat", 12, 3, small, []liveStep{liveOut("a\x1b[3b\r\n界\x1b[2b\a\x1b[b")}},
		{"title, progress and clipboard", 10, 3, small, []liveStep{liveOut("\x1b]0;tïtle\x07\x1b]9;4;1;50\x07x\x1b]9;4;2\x1b\\\x1b]2;other\x1b\\\x1b]9;4;0\x07\x1b]52;c;aGk=\x07\x1b]9;note\x07")}},
		{"host colors and geometry", 10, 3, small, []liveStep{
			host(func(s *Screen) {
				s.SetDefaultColors(renderer.RGB{R: 1, G: 2, B: 3}, renderer.RGB{R: 4}, true)
				s.SetColorScheme(true)
				s.SetGeometry(Geometry{Cols: 10, Rows: 3, PixelWidth: 100, PixelHeight: 60})
			}),
			liveOut("\x1b[?2031h" + liveQueries),
			host(func(s *Screen) { s.SetColorScheme(false) }),
			liveOut(liveQueries),
			host((*Screen).ClearColorScheme),
			liveOut(liveQueries),
		}},
		{"wide and combined characters", 7, 3, small, []liveStep{liveOut("ab界界界cd\r\n👍🏽é e\u0301 a\u200db\r\n\x1b[1;4Hx\x1b[2@\x1b[P한국어\r\n\r\n\r\nz")}},
		{"alternate screen", 8, 3, small, []liveStep{liveOut("primary text wraps\r\n\x1b[31m\x1b[2;3r\x1b7\x1b[?1049halt界\r\n\r\n\r\n\r\nmore\x1b[2;2r\x1b7\x1b[?1049lback\x1b8!\x1b[?47hx\x1b[?1047h y\x1b[?47lz\x1b[?1049l" + liveQueries)}},
		{"resize", 8, 3, small, []liveStep{
			liveOut("a long line that wraps\r\n\x1b7short"),
			liveResize(5, 2),
			liveOut("\x1b8X\r\nmore words here"),
			liveResize(12, 4),
			liveOut("tail\r\n\x1b[31"),
			liveResize(9, 3),
			liveOut("m\xe7\x95"),
			liveResize(8, 3),
			liveOut("\x8cend" + liveQueries),
		}},
		{"resize on the alternate screen", 8, 3, small, []liveStep{
			liveOut("primary line that wraps\x1b[?1049halternate"),
			liveResize(4, 2),
			liveOut("ab"),
			liveResize(0, 0),
			liveOut("lost\x1b[2;2H\x1b7"),
			liveResize(10, 4),
			liveOut("\x1b8cd\x1b[?1049lef\r\ngh"),
		}},
		{"collapsed", 6, 2, small, []liveStep{liveOut("ab\x1b7"), liveResize(0, 4), liveOut("cd\r\n\x1b[5Cx"), liveResize(3, 0), liveOut("e\x1bM"), liveResize(6, 2), liveOut("f\x1b8g")}},
		{"reset", 8, 3, small, []liveStep{liveOut("a\r\nb\r\nc\r\nd\x1b[?1049h\x1b[>3u\x1bcnew" + liveQueries)}},
		{"cancelled and unknown sequences", 10, 3, small, []liveStep{liveOut("a\x1b[1\x18b\x1b]0;x\x1ac\x1bPdcs\x1b\\d\x1b^pm\x1b\\\x1bXsos\x1b\\\x1b_apc\x1b\\e\x1b[12\x1b[mf\x1b(\x1b=\x1b\x01g\xff\xc3h")}},
		{"erased history", 8, 2, small, []liveStep{liveOut("a\r\nb\r\nc\r\nd\x1b[3Je\r\nf\r\ng\x1b[3J\x1b[3J\x1b[?1049h\x1b[3J\x1b[?1049lh\r\ni\x1b[3Jj")}},
		{"byte limit", 8, 2, HistoryConfig{MaxBytes: 700, ChunkRows: 3}, []liveStep{liveOut("\x1b[31ma\r\n\x1b[32mb\r\nc\r\n\x1b[1md\r\ne\r\nf\r\n\x1b[mg\r\nh\r\ni\r\nj\r\nk\r\nl")}},
		{"images leave text alone", 10, 3, small, []liveStep{liveOut("a\x1b_Ga=t,i=1,f=24,s=1,v=1;AAAA\x1b\\b\x1b_Ga=t,f=24,s=1,v=1;AA\x18c\x1b_Ga=q,i=2,f=24,s=1,v=1;AAAA\x9cd\x1b_Gbad\x1b\x1b\\e\x1b_Gcut\x1b[31mf")}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			newScreen := liveScreen(tt.width, tt.height, tt.config)
			for cut := range liveLength(tt.steps) + 1 {
				checkLiveCut(t, newScreen, tt.steps, cut, false)
				checkLiveCut(t, newScreen, tt.steps, cut, true)
			}
		})
	}
}

func TestRestoreLiveContinuesOversizedSequences(t *testing.T) {
	long := strings.Repeat("7", maxEscapeBufferLen)
	tests := []struct {
		name, start, end string
	}{
		{"CSI", "\x1b[", "mtext"},
		{"OSC", "\x1b]0;", "\x07text"},
		{"OSC ended by another sequence", "\x1b]0;", "\x1b[31mtext"},
		{"DCS", "\x1bP", "\x1b\\text"},
		{"APC", "\x1b_", "\x18text"},
		{"PM", "\x1b^", "\x1atext"},
		{"SOS", "\x1bX", "\x1b\\text"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			data := "ab" + tt.start + long + tt.end
			limit := 2 + maxEscapeBufferLen
			for _, cut := range []int{2 + len(tt.start), limit - 1, limit, limit + 1, limit + 2, len(data) - len(tt.end), len(data) - 4, len(data) - 1} {
				checkLiveCut(t, liveScreen(8, 2, HistoryConfig{MaxRows: 4}), []liveStep{liveOut(data)}, cut, false)
			}
		})
	}
}

func TestRestoreLiveContinuesOversizedImageCommand(t *testing.T) {
	const start = "ab\x1b_Ga=T,f=24,s=1,v=1;"
	data := start + strings.Repeat("A", maxKittyEscapeBufferLen) + "\x1b\\text"
	// Both cuts fall where the command is already ignored.
	for _, cut := range []int{len("ab") + maxKittyEscapeBufferLen + 1, len(data) - len("\\text")} {
		t.Run(fmt.Sprint(cut), func(t *testing.T) {
			checkLiveCut(t, liveScreen(8, 2, HistoryConfig{MaxRows: 4}), []liveStep{liveOut(data)}, cut, false)
		})
	}
}

// TestCheckLiveCutSeesEveryCallback keeps the comparison of checkLiveCut from
// passing on callbacks that no stream reaches.
func TestCheckLiveCutSeesEveryCallback(t *testing.T) {
	const output = "\a\x1b]9;n\x07\x1b]9;4;1\x07\x1b]9;4;0\x07\x1b]52;c;aGk=\x07\x1b[5na\r\nb\r\nc"
	calls := checkLiveCut(t, liveScreen(4, 2, HistoryConfig{MaxRows: 4}), []liveStep{liveOut(output)}, 0, false)
	for _, kind := range []string{"bell", "notify", "progress", "clipboard", "response", "evicted"} {
		require.True(t, slices.ContainsFunc(calls, func(call string) bool { return strings.HasPrefix(call, kind) }), kind)
	}
}

// TestRestoreLiveAfterLostImages covers commands that depend on a lost image
// but do not move the cursor (C=1): the screen then stays the same.
func TestRestoreLiveAfterLostImages(t *testing.T) {
	tests := []struct{ name, before, after string }{
		{"continued upload", "\x1b_Ga=t,i=5,f=24,s=2,v=1,m=1;AAAA\x1b\\", "\x1b_Gm=0;AAAA\x1b\\text"},
		{"continued chunk", "\x1b_Ga=T,i=5,f=24,s=2,v=1,C=1,m=1;AAAA\x1b\\\x1b_Gm=0;AA", "AA\x1b\\text"},
		{"placement of a lost image", "\x1b_Ga=t,i=5,f=24,s=1,v=1;AAAA\x1b\\", "\x1b_Ga=p,i=5,C=1\x1b\\text"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			s := NewScreen(10, 2)
			s.Write([]byte(tt.before))
			restored := liveRestore(t, s)
			require.Nil(t, restored.GraphicsSnapshot())
			s.Write([]byte(tt.after))
			restored.Write([]byte(tt.after))
			require.Equal(t, liveDump(s), liveDump(restored))
		})
	}
}

// TestRestoreLiveLayoutDiffersAfterLostImages shows the difference that a lost
// image makes when the command moves the cursor.
func TestRestoreLiveLayoutDiffersAfterLostImages(t *testing.T) {
	s := NewScreenWithHistory(10, 3, HistoryConfig{MaxRows: 10})
	s.Write([]byte("\r\n\r\n\x1b_Ga=t,i=5,f=24,s=1,v=1;AAAA\x1b\\")) // cursor on the last row
	require.True(t, s.HasUnsavedImages())
	restored := liveRestore(t, s)

	const after = "\x1b_Ga=p,i=5,c=4,r=3\x1b\\text"
	s.Write([]byte(after))
	restored.Write([]byte(after))

	require.Equal(t, [2]int{2, 8}, [2]int{s.Row, s.Col})
	require.Equal(t, 2, s.History().Len())
	require.Equal(t, [2]int{2, 4}, [2]int{restored.Row, restored.Col})
	require.Zero(t, restored.History().Len())
}

func TestHasUnsavedImages(t *testing.T) {
	const (
		store = "\x1b_Ga=t,i=1,f=24,s=1,v=1;AAAA\x1b\\"
		show  = "\x1b_Ga=T,i=2,f=24,s=1,v=1;AAAA\x1b\\"
		alt   = "\x1b[?1049h"
		main  = "\x1b[?1049l"
	)
	tests := []struct {
		name, output string
		want         bool
	}{
		{"new screen", "", false},
		{"text", "text", false},
		{"support query", "\x1b_Ga=q,i=1,f=24,s=1,v=1;AAAA\x1b\\", false},
		{"unfinished command", "\x1b_Ga=T,f=24,s=1,v=1;AA", false},
		{"stored upload", store, true},
		{"placement", show, true},
		{"deleted", show + "\x1b_Ga=d,d=I,i=2\x1b\\", false},
		{"placement cleared, upload kept", show + "\x1b[2J", true},
		{"unfinished displayed upload", "\x1b_Ga=T,f=24,s=2,v=1,m=1;AAAA\x1b\\", true},
		{"unfinished stored upload", "\x1b_Ga=t,f=24,s=2,v=1,m=1;AAAA\x1b\\", true},
		{"unfinished stored upload, then ended", "\x1b_Ga=t,f=24,s=2,v=1,m=1;AAAA\x1b\\\x1b_Gm=0;AAAA\x1b\\", true},
		{"unfinished stored upload, then failed", "\x1b_Ga=t,f=24,s=2,v=1,m=1;AAAA\x1b\\\x1b_Gm=0;!!!!\x1b\\", false},
		{"unfinished stored upload, then erased", "\x1b_Ga=t,f=24,s=2,v=1,m=1;AAAA\x1b\\\x1b[2J", false},
		{"unfinished stored upload behind the alternate screen", "\x1b_Ga=t,f=24,s=2,v=1,m=1;AAAA\x1b\\" + alt, true},
		{"primary image behind the alternate screen", show + alt, true},
		{"primary unfinished upload behind the alternate screen", "\x1b_Ga=T,f=24,s=2,v=1,m=1;AAAA\x1b\\" + alt, true},
		{"alternate image", alt + show, true},
		{"alternate image left behind", alt + show + main, false},
		{"reset", show + "\x1bc", false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			s := NewScreen(10, 3)
			s.Write([]byte(tt.output))
			var got bool
			require.Zero(t, testing.AllocsPerRun(10, func() { got = s.HasUnsavedImages() }))
			require.Equal(t, tt.want, got)
			require.False(t, liveRestore(t, s).HasUnsavedImages())
		})
	}
	require.False(t, (*Screen)(nil).HasUnsavedImages())
}

// TestRestoreLiveContinuesRecordedStreams cuts the recorded Kitty streams of
// the module. A cut with images in the screen is left out: they are not saved,
// and later commands of the stream refer to them.
func TestRestoreLiveContinuesRecordedStreams(t *testing.T) {
	const cuts = 12
	for _, path := range []string{"internal/graphicsharness/testdata/demo.apc", "protocol/kittygraphics/testdata/kitten-icat-stream-chunk.bin"} {
		t.Run(path, func(t *testing.T) {
			recorded, err := os.ReadFile(path)
			require.NoError(t, err)
			data := "before\r\n" + string(recorded) + "\r\nafter\x1b[6n"
			compared := 0
			for i := range cuts + 1 {
				cut := i * len(data) / cuts
				probe := NewScreenWithHistory(20, 5, HistoryConfig{MaxRows: 8})
				probe.Write([]byte(data[:cut]))
				if probe.graphics != nil {
					continue
				}
				compared++
				checkLiveCut(t, liveScreen(20, 5, HistoryConfig{MaxRows: 8}), []liveStep{liveOut(data)}, cut, false)
			}
			t.Logf("compared %d of %d cuts of %d bytes", compared, cuts+1, len(data))
			require.Positive(t, compared)
		})
	}
}

func TestRestoreLiveLargeGrid(t *testing.T) {
	tests := []struct {
		name          string
		width, height int
	}{
		{"several row blobs", 3, 2*maxHistoryChunkRows + 7},
		{"no rows", 5, 0},
		{"no columns", 0, 3},
		{"empty", 0, 0},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			s := NewScreen(tt.width, tt.height)
			for i := range tt.height {
				s.Write(fmt.Appendf(nil, "\x1b[%dH%d", i+1, i%10))
			}
			liveRestore(t, s)
		})
	}
}

func liveFrame(body []byte) []byte {
	data := append([]byte(liveMagic), make([]byte, liveHeaderBytes-4)...)
	binary.BigEndian.PutUint32(data[4:], liveVersion)
	binary.BigEndian.PutUint64(data[8:], uint64(len(body)))
	binary.BigEndian.PutUint32(data[16:], crc32.Checksum(body, liveChecksum))
	return append(data, body...)
}

func TestRestoreLiveRejectsBadData(t *testing.T) {
	const secret = "s3cret"
	s := NewScreenWithHistory(8, 2, HistoryConfig{MaxRows: 4})
	s.Write([]byte("\x1b]0;" + secret + "\x07" + secret + "\r\n界\r\nx"))
	data, err := s.MarshalLive()
	require.NoError(t, err)
	body := data[liveHeaderBytes:]
	changed := func(i int) []byte {
		out := slices.Clone(data)
		out[i] ^= 1
		return out
	}
	tests := []struct {
		name string
		data []byte
	}{
		{"empty", nil},
		{"magic", changed(0)},
		{"length", changed(15)},
		{"checksum", changed(19)},
		{"body", changed(len(data) - 1)},
		{"short", data[:len(data)-1]},
		{"trailing", append(slices.Clone(data), 0)},
		{"trailing inside the frame", liveFrame(append(slices.Clone(body), 0))},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			restored, err := RestoreLive(tt.data, HistoryConfig{MaxRows: 4})
			require.ErrorIs(t, err, errInvalidLive)
			require.NotContains(t, err.Error(), secret)
			require.Nil(t, restored)
		})
	}
	t.Run("other version", func(t *testing.T) {
		other := slices.Clone(data)
		binary.BigEndian.PutUint32(other[4:], liveVersion+1)
		_, err := RestoreLive(other, HistoryConfig{})
		require.ErrorIs(t, err, ErrLiveVersion)
		require.NotErrorIs(t, err, errInvalidLive)
		require.NotContains(t, err.Error(), secret)
		other[len(other)-1] ^= 1 // damaged, whatever its version
		_, err = RestoreLive(other, HistoryConfig{})
		require.ErrorIs(t, err, errInvalidLive)
		require.NotErrorIs(t, err, ErrLiveVersion)
	})
	t.Run("every truncation", func(t *testing.T) {
		for n := range len(body) {
			_, err := RestoreLive(liveFrame(body[:n]), HistoryConfig{})
			require.Error(t, err, "body of %d bytes", n)
		}
	})
}

func TestRestoreLiveRejectsInconsistentState(t *testing.T) {
	tests := []struct {
		name   string
		change func(*Screen)
	}{
		{"row outside", func(s *Screen) { s.Row = 2 }},
		{"column outside", func(s *Screen) { s.Col = 9 }},
		{"scroll region", func(s *Screen) { s.scrollBottom = 2 }},
		{"geometry", func(s *Screen) { s.geometry.Cols++ }},
		{"row ID not allocated", func(s *Screen) { s.nextRowID = 1 }},
		{"duplicate row ID", func(s *Screen) { s.buffer.rowIDs[1] = s.buffer.rowIDs[0] }},
		{"row ID space", func(s *Screen) { s.nextRowID = maxLiveRowID + 1 }},
		{"orphan continuation", func(s *Screen) { s.frame.Set(0, 0, renderer.Cell{Continuation: true}) }},
		{"saved cursor", func(s *Screen) { s.savedCursor.row = -1 }},
		{"keyboard", func(s *Screen) { s.kittyKeyboard = kittyKeyboardStack{32} }},
		{"mouse", func(s *Screen) { s.mouseMode = 1 }},
		{"cursor style", func(s *Screen) { s.cursorStyle = 7 }},
		{"progress", func(s *Screen) { s.progressState = 5 }},
		{"ignored sequence", func(s *Screen) { s.discard = 'z' }},
		{"two parser states", func(s *Screen) { s.discard, s.escapeBuf = '[', []byte{0x1b} }},
		{"whole character pending", func(s *Screen) { s.escapeBuf = []byte("a") }},
		{"history row ID space", func(s *Screen) { s.history = &History{nextRowID: maxLiveRowID + 1} }},
		{"escape too long", func(s *Screen) { s.escapeBuf = append([]byte("\x1b["), make([]byte, maxEscapeBufferLen)...) }},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			s := NewScreen(8, 2)
			tt.change(s)
			_, err := s.MarshalLive()
			require.ErrorIs(t, err, errInvalidLive)
			// The same state written by another writer is refused too.
			c := &liveCodec{}
			c.screen(s)
			_, err = RestoreLive(liveFrame(c.data), HistoryConfig{})
			require.Error(t, err)
		})
	}
}

func TestRestoreLiveHistory(t *testing.T) {
	config := HistoryConfig{MaxRows: 8, ChunkRows: 2}
	s := NewScreenWithHistory(6, 2, config)
	s.Write([]byte("a\r\nb\r\nc\r\nd\r\ne\r\nf"))
	data, err := s.MarshalLive()
	require.NoError(t, err)
	view := s.History().SealAndView()
	other := NewHistory(config)
	require.NoError(t, other.AppendWithID([]renderer.Cell{{Rune: 'x'}}, LineBound{End: 1}, s.RowID(0)))
	unallocated := NewHistory(config)
	require.NoError(t, unallocated.AppendWithID([]renderer.Cell{{Rune: 'x'}}, LineBound{End: 1}, 1000))

	tests := []struct {
		name   string
		config HistoryConfig
		views  []HistoryView
		rows   int
		fails  bool
	}{
		{name: "whole", config: config, views: []HistoryView{view}, rows: view.Len()},
		{name: "trimmed", config: HistoryConfig{MaxRows: 3}, views: []HistoryView{view}, rows: 3},
		{name: "disabled", config: HistoryConfig{}, views: []HistoryView{view}},
		{name: "disabled, bad views ignored", config: HistoryConfig{}, views: []HistoryView{view, view}},
		{name: "none given", config: config},
		{name: "repeated rows", config: config, views: []HistoryView{view, view}, fails: true},
		{name: "live row", config: config, views: []HistoryView{other.View()}, fails: true},
		{name: "row not allocated yet", config: config, views: []HistoryView{unallocated.View()}, fails: true},
		{name: "disabled, row IDs out of range", config: HistoryConfig{}, views: []HistoryView{{nextRowID: maxLiveRowID + 1}}, fails: true},
		{name: "bad config", config: HistoryConfig{MaxRows: -1}, fails: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			restored, err := RestoreLive(data, tt.config, tt.views...)
			if tt.fails {
				require.Error(t, err)
				return
			}
			require.NoError(t, err)
			require.NotNil(t, restored.History())
			require.Equal(t, tt.rows, restored.History().Len())
			// Later eviction must leave the given views as they were.
			before := fmt.Sprint(view.Row(0), view.Row(view.Len()-1))
			restored.Write([]byte(strings.Repeat("new\r\n", 40)))
			require.Equal(t, before, fmt.Sprint(view.Row(0), view.Row(view.Len()-1)))
		})
	}
}

// TestRestoreLiveEnablesHistoryLater covers screens saved with no history.
func TestRestoreLiveEnablesHistoryLater(t *testing.T) {
	tests := []struct {
		name string
		s    *Screen
	}{
		{"no history", NewScreen(6, 2)},
		{"disabled history", NewScreenWithHistory(6, 2, HistoryConfig{})},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			tt.s.Write([]byte("a\r\nb\r\nc"))
			restored := liveRestore(t, tt.s)
			require.NotNil(t, restored.History())
			require.Equal(t, HistoryConfig{}, restored.History().Limits())
			require.NoError(t, restored.History().SetLimits(HistoryConfig{MaxRows: 4}))
			restored.Write([]byte("\r\nd"))
			require.Equal(t, 1, restored.History().Len())
		})
	}
}

// TestRestoreLiveCaptureOrder shows why both captures need one lock: history
// taken before the screen loses the rows that scrolled in between, silently.
func TestRestoreLiveCaptureOrder(t *testing.T) {
	config := HistoryConfig{MaxRows: 8}
	s := NewScreenWithHistory(6, 2, config)
	s.Write([]byte("a\r\nb\r\nc"))
	early := s.History().SealAndView()
	s.Write([]byte("\r\nd"))
	data, err := s.MarshalLive()
	require.NoError(t, err)
	restored, err := RestoreLive(data, config, early)
	require.NoError(t, err)
	require.Equal(t, 1, restored.History().Len())
	require.Equal(t, 2, s.History().Len())
}

func TestRestoreLiveAllocationIsBoundedByTheData(t *testing.T) {
	// A grid of 7500x256 cells whose row blob declares them all and holds none.
	blob := []byte(historyMagic)
	blob = binary.BigEndian.AppendUint32(blob, 1)
	blob = binary.BigEndian.AppendUint64(blob, 300)
	for _, v := range []uint32{7500, 256, 1, 0} {
		blob = binary.BigEndian.AppendUint32(blob, v)
	}
	c := &liveCodec{}
	for _, v := range []int{7500, 256, 0, 0} {
		c.int(&v)
	}
	next := uint64(300)
	c.uint64(&next)
	c.bytes(&blob, len(blob))
	data := liveFrame(c.data)

	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)
	_, err := RestoreLive(data, HistoryConfig{})
	runtime.ReadMemStats(&after)
	require.ErrorIs(t, err, errInvalidLive)
	require.Less(t, after.TotalAlloc-before.TotalAlloc, uint64(64<<10))
}

// TestRestoreLiveErasures: a reader comparing two values of Erasures sees the
// same answer with and without a restore in between.
func TestRestoreLiveErasures(t *testing.T) {
	config := HistoryConfig{MaxRows: 4}
	tests := []struct {
		name    string
		restore HistoryConfig
	}{
		{"same limits", config},
		{"fewer rows", HistoryConfig{MaxRows: 1}},
		{"history disabled", HistoryConfig{}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			s := NewScreenWithHistory(6, 2, config)
			s.Write([]byte("a\r\nb\r\nc"))
			before := s.History().Erasures()
			s.Write([]byte("\x1b[3J\r\nd\r\ne")) // the reader missed this write
			data, err := s.MarshalLive()
			require.NoError(t, err)
			restored, err := RestoreLive(data, tt.restore, liveHistoryViews(t, s)...)
			require.NoError(t, err)
			require.NotEqual(t, before, restored.History().Erasures())
			require.Equal(t, s.History().Erasures(), restored.History().Erasures())

			require.NoError(t, restored.History().SetLimits(config))
			held := restored.History().Erasures()
			restored.Write([]byte("\r\nf\r\ng\x1b[3J"))
			require.Equal(t, held+1, restored.History().Erasures())
		})
	}
}

// TestRestoreLiveKeepsNextRowID: with no row in the history, only the live
// state tells the next ID, so that both sides give the same one to a new row.
func TestRestoreLiveKeepsNextRowID(t *testing.T) {
	enabled, disabled := HistoryConfig{MaxRows: 8}, HistoryConfig{}
	tests := []struct {
		name          string
		saved, config HistoryConfig
		views         bool
	}{
		{"zero config, no views", enabled, disabled, false},
		{"zero config, views", enabled, disabled, true},
		{"disabled on both sides", disabled, disabled, true},
		{"enabled, no views", enabled, enabled, false},
		{"disabled after use", disabled, enabled, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			s := NewScreenWithHistory(6, 2, enabled)
			s.Write([]byte("a\r\nb\r\nc\r\nd\r\ne"))
			require.NoError(t, s.History().SetLimits(tt.saved))
			data, err := s.MarshalLive()
			require.NoError(t, err)
			var views []HistoryView
			if tt.views {
				views = liveHistoryViews(t, s)
			}
			restored, err := RestoreLive(data, tt.config, views...)
			require.NoError(t, err)
			require.Equal(t, RowID(4), s.History().NextRowID())
			require.Equal(t, s.History().NextRowID(), restored.History().NextRowID())

			var ids [2]RowID
			for i, screen := range []*Screen{s, restored} {
				h := screen.History()
				require.NoError(t, h.SetLimits(enabled))
				require.NoError(t, h.Append([]renderer.Cell{{Rune: 'x'}}, LineBound{End: 1}))
				ids[i] = h.View().RowID(h.Len() - 1)
			}
			require.Equal(t, ids[0], ids[1])
		})
	}

	// The larger value of the live state and the views wins.
	ahead := NewHistory(enabled)
	require.NoError(t, ahead.AppendWithID([]renderer.Cell{{Rune: 'x'}}, LineBound{End: 1}, 100))
	data, err := NewScreen(6, 2).MarshalLive()
	require.NoError(t, err)
	restored, err := RestoreLive(data, disabled, ahead.View())
	require.NoError(t, err)
	require.Equal(t, RowID(101), restored.History().NextRowID())
}
