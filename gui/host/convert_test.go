package host

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"

	"bnema.dev/libnefer/gui"
	"bnema.dev/libnefer/wayland"
)

func TestPointerInput(t *testing.T) {
	const mods = gui.ModShift | gui.ModCapsLock
	tests := []struct {
		name string
		ev   wayland.PointerEvent
		zoom float64
		want gui.Input
		ok   bool
	}{
		{"enter", wayland.PointerEvent{Kind: wayland.PointerEnter, X: 20, Y: 40}, 2,
			gui.Input{Kind: gui.InputPointerMotion, X: 10, Y: 20}, true},
		{"motion", wayland.PointerEvent{Kind: wayland.PointerMotion, X: 20, Y: 40}, 2,
			gui.Input{Kind: gui.InputPointerMotion, X: 10, Y: 20}, true},
		{"leave", wayland.PointerEvent{Kind: wayland.PointerLeave, X: 20, Y: 40}, 2,
			gui.Input{Kind: gui.InputPointerLeave, X: 10, Y: 20}, true},
		{"press carries mods", wayland.PointerEvent{Kind: wayland.PointerButton, X: 4, Y: 6, Button: 272, Pressed: true}, 2,
			gui.Input{Kind: gui.InputPointerPress, X: 2, Y: 3, Button: 272, Pressed: true, Modifiers: mods}, true},
		{"release has no mods", wayland.PointerEvent{Kind: wayland.PointerButton, X: 4, Y: 6, Button: 272}, 2,
			gui.Input{Kind: gui.InputPointerRelease, X: 2, Y: 3, Button: 272}, true},
		{"zoomed finger axis", wayland.PointerEvent{Kind: wayland.PointerAxis, X: 8, Y: 8, DX: 3, DY: -6,
			Source: wayland.AxisSourceFinger, Time: 1500}, 1.5,
			gui.Input{Kind: gui.InputPointerAxis, X: 8 / 1.5, Y: 8 / 1.5, DX: 2, DY: -4,
				Source: gui.AxisSourceFinger, Time: 1500 * time.Millisecond}, true},
		{"zoomed continuous axis", wayland.PointerEvent{Kind: wayland.PointerAxis, DY: 4,
			Source: wayland.AxisSourceContinuous}, 2,
			gui.Input{Kind: gui.InputPointerAxis, DY: 2, Source: gui.AxisSourceContinuous}, true},
		{"zoomed wheel axis", wayland.PointerEvent{Kind: wayland.PointerAxis, DY: 15, Value120Y: 120,
			Source: wayland.AxisSourceWheel, Time: 7}, 2,
			gui.Input{Kind: gui.InputPointerAxis, DY: 15, Value120Y: 120,
				Source: gui.AxisSourceWheel, Time: 7 * time.Millisecond}, true},
		{"zoomed wheel tilt axis", wayland.PointerEvent{Kind: wayland.PointerAxis, DX: 15, Value120X: -240,
			Source: wayland.AxisSourceWheelTilt}, 2,
			gui.Input{Kind: gui.InputPointerAxis, DX: 15, Value120X: -240, Source: gui.AxisSourceWheelTilt}, true},
		{"stop-only frame", wayland.PointerEvent{Kind: wayland.PointerAxis, StopX: true, StopY: true,
			Source: wayland.AxisSourceFinger, Time: 9}, 1,
			gui.Input{Kind: gui.InputPointerAxis, StopX: true, StopY: true,
				Source: gui.AxisSourceFinger, Time: 9 * time.Millisecond}, true},
		{"zoom 0 is 1", wayland.PointerEvent{Kind: wayland.PointerMotion, X: 5, Y: 7}, 0,
			gui.Input{Kind: gui.InputPointerMotion, X: 5, Y: 7}, true},
		{"negative zoom is 1", wayland.PointerEvent{Kind: wayland.PointerAxis, DY: 3}, -2,
			gui.Input{Kind: gui.InputPointerAxis, DY: 3}, true},
		{"unknown kind", wayland.PointerEvent{Kind: 0, X: 5}, 1, gui.Input{}, false},
		{"unknown high kind", wayland.PointerEvent{Kind: 200, X: 5}, 1, gui.Input{}, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, ok := PointerInput(&tt.ev, tt.zoom, mods)
			assert.Equal(t, tt.ok, ok)
			assert.Equal(t, tt.want, got)
		})
	}
}

func TestModifiers(t *testing.T) {
	tests := []struct {
		in   wayland.Modifiers
		want gui.Modifiers
	}{
		{0, 0},
		{wayland.ModShift, gui.ModShift},
		{wayland.ModCtrl, gui.ModCtrl},
		{wayland.ModAlt, gui.ModAlt},
		{wayland.ModSuper, gui.ModSuper},
		{wayland.ModCapsLock, gui.ModCapsLock},
		{wayland.ModNumLock, gui.ModNumLock},
		{1 << 6, 0},
		{1 << 7, 0},
	}
	for _, tt := range tests {
		assert.Equal(t, tt.want, Modifiers(tt.in), "modifiers %#x", tt.in)
	}
}

func TestKeyInput(t *testing.T) {
	all := wayland.ModShift | wayland.ModCtrl | wayland.ModAlt | wayland.ModSuper |
		wayland.ModCapsLock | wayland.ModNumLock
	text := []byte("a")
	ev := wayland.KeyEvent{Keycode: 30, Keysym: 0x61, Modifiers: all | 1<<7, Pressed: true, Repeat: true, Text: text}
	got := KeyInput(&ev)
	assert.Equal(t, gui.Input{
		Kind: gui.InputKey, Keysym: 0x61, Text: text, Pressed: true, Repeat: true,
		Modifiers: gui.ModShift | gui.ModCtrl | gui.ModAlt | gui.ModSuper |
			gui.ModCapsLock | gui.ModNumLock,
	}, got)
	assert.Same(t, &text[0], &got.Text[0], "Text aliases the event")

	rel := wayland.KeyEvent{Keysym: 0x61}
	assert.Equal(t, gui.Input{Kind: gui.InputKey, Keysym: 0x61}, KeyInput(&rel))
}

func TestAxisSource(t *testing.T) {
	tests := []struct {
		in   wayland.AxisSource
		want gui.AxisSource
	}{
		{wayland.AxisSourceUnknown, gui.AxisSourceUnknown},
		{wayland.AxisSourceWheel, gui.AxisSourceWheel},
		{wayland.AxisSourceFinger, gui.AxisSourceFinger},
		{wayland.AxisSourceContinuous, gui.AxisSourceContinuous},
		{wayland.AxisSourceWheelTilt, gui.AxisSourceWheelTilt},
		{99, gui.AxisSourceUnknown},
	}
	for _, tt := range tests {
		assert.Equal(t, tt.want, AxisSource(tt.in), "source %d", tt.in)
	}
}

func TestCursor(t *testing.T) {
	tests := []struct {
		in   gui.Cursor
		want wayland.CursorShape
	}{
		{gui.CursorDefault, wayland.CursorDefault},
		{gui.CursorPointer, wayland.CursorPointer},
		{gui.CursorText, wayland.CursorText},
		{gui.CursorNotAllowed, wayland.CursorNotAllowed},
		{gui.CursorColResize, wayland.CursorColResize},
		{gui.CursorRowResize, wayland.CursorRowResize},
		{200, wayland.CursorDefault},
	}
	for _, tt := range tests {
		assert.Equal(t, tt.want, Cursor(tt.in), "cursor %d", tt.in)
	}
}

func TestRendererConfig(t *testing.T) {
	fb := &wayland.Feedback{MainDevice: 0xe280, Formats: []wayland.Format{
		{FourCC: 0x34325241, Modifier: 0}, {FourCC: 0x34325258, Modifier: 0x0100000000000001}, {FourCC: 0x34325241, Modifier: 7},
	}}
	base := gui.RendererConfig{MainDevice: 1, Formats: []gui.Format{{FourCC: 1}}, Styles: "app.css", Transparent: true}
	got := RendererConfig(fb, base)
	assert.Equal(t, gui.RendererConfig{MainDevice: 0xe280, Styles: "app.css", Transparent: true, Formats: []gui.Format{
		{FourCC: 0x34325241, Modifier: 0}, {FourCC: 0x34325258, Modifier: 0x0100000000000001}, {FourCC: 0x34325241, Modifier: 7},
	}}, got)
	assert.Equal(t, []gui.Format{{FourCC: 1}}, base.Formats, "base is not modified")
	fb.Formats[0].FourCC = 0
	assert.Equal(t, uint32(0x34325241), got.Formats[0].FourCC, "formats are copied")
}

func TestAllocConverters(t *testing.T) {
	pev := wayland.PointerEvent{Kind: wayland.PointerAxis, DX: 1, DY: 2, Source: wayland.AxisSourceFinger}
	kev := wayland.KeyEvent{Keysym: 0x61, Text: []byte("a"), Modifiers: wayland.ModShift | wayland.ModNumLock}
	var sink gui.Input
	var shape wayland.CursorShape
	allocs := testing.AllocsPerRun(100, func() {
		sink, _ = PointerInput(&pev, 2, gui.ModCtrl)
		sink = KeyInput(&kev)
		sink.Modifiers |= Modifiers(wayland.ModCapsLock)
		sink.Source = AxisSource(wayland.AxisSourceWheel)
		shape = Cursor(gui.CursorText)
	})
	assert.Zero(t, allocs)
	_, _ = sink, shape
}
