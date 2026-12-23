package host

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"

	nefergui "bnema.dev/libnefer/gui"
	"bnema.dev/libnefer/wayland"
)

func TestPointerInput(t *testing.T) {
	const mods = nefergui.ModShift | nefergui.ModCapsLock
	tests := []struct {
		name string
		ev   wayland.PointerEvent
		zoom float64
		want nefergui.Input
		ok   bool
	}{
		{"enter", wayland.PointerEvent{Kind: wayland.PointerEnter, X: 20, Y: 40}, 2,
			nefergui.Input{Kind: nefergui.InputPointerMotion, X: 10, Y: 20}, true},
		{"motion", wayland.PointerEvent{Kind: wayland.PointerMotion, X: 20, Y: 40}, 2,
			nefergui.Input{Kind: nefergui.InputPointerMotion, X: 10, Y: 20}, true},
		{"leave", wayland.PointerEvent{Kind: wayland.PointerLeave, X: 20, Y: 40}, 2,
			nefergui.Input{Kind: nefergui.InputPointerLeave, X: 10, Y: 20}, true},
		{"press carries mods", wayland.PointerEvent{Kind: wayland.PointerButton, X: 4, Y: 6, Button: 272, Pressed: true}, 2,
			nefergui.Input{Kind: nefergui.InputPointerPress, X: 2, Y: 3, Button: 272, Pressed: true, Modifiers: mods}, true},
		{"release has no mods", wayland.PointerEvent{Kind: wayland.PointerButton, X: 4, Y: 6, Button: 272}, 2,
			nefergui.Input{Kind: nefergui.InputPointerRelease, X: 2, Y: 3, Button: 272}, true},
		{"zoomed finger axis", wayland.PointerEvent{Kind: wayland.PointerAxis, X: 8, Y: 8, DX: 3, DY: -6,
			Source: wayland.AxisSourceFinger, Time: 1500}, 1.5,
			nefergui.Input{Kind: nefergui.InputPointerAxis, X: 8 / 1.5, Y: 8 / 1.5, DX: 2, DY: -4,
				Source: nefergui.AxisSourceFinger, Time: 1500 * time.Millisecond}, true},
		{"zoomed continuous axis", wayland.PointerEvent{Kind: wayland.PointerAxis, DY: 4,
			Source: wayland.AxisSourceContinuous}, 2,
			nefergui.Input{Kind: nefergui.InputPointerAxis, DY: 2, Source: nefergui.AxisSourceContinuous}, true},
		{"zoomed wheel axis", wayland.PointerEvent{Kind: wayland.PointerAxis, DY: 15, Value120Y: 120,
			Source: wayland.AxisSourceWheel, Time: 7}, 2,
			nefergui.Input{Kind: nefergui.InputPointerAxis, DY: 15, Value120Y: 120,
				Source: nefergui.AxisSourceWheel, Time: 7 * time.Millisecond}, true},
		{"zoomed wheel tilt axis", wayland.PointerEvent{Kind: wayland.PointerAxis, DX: 15, Value120X: -240,
			Source: wayland.AxisSourceWheelTilt}, 2,
			nefergui.Input{Kind: nefergui.InputPointerAxis, DX: 15, Value120X: -240, Source: nefergui.AxisSourceWheelTilt}, true},
		{"stop-only frame", wayland.PointerEvent{Kind: wayland.PointerAxis, StopX: true, StopY: true,
			Source: wayland.AxisSourceFinger, Time: 9}, 1,
			nefergui.Input{Kind: nefergui.InputPointerAxis, StopX: true, StopY: true,
				Source: nefergui.AxisSourceFinger, Time: 9 * time.Millisecond}, true},
		{"zoom 0 is 1", wayland.PointerEvent{Kind: wayland.PointerMotion, X: 5, Y: 7}, 0,
			nefergui.Input{Kind: nefergui.InputPointerMotion, X: 5, Y: 7}, true},
		{"negative zoom is 1", wayland.PointerEvent{Kind: wayland.PointerAxis, DY: 3}, -2,
			nefergui.Input{Kind: nefergui.InputPointerAxis, DY: 3}, true},
		{"unknown kind", wayland.PointerEvent{Kind: 0, X: 5}, 1, nefergui.Input{}, false},
		{"unknown high kind", wayland.PointerEvent{Kind: 200, X: 5}, 1, nefergui.Input{}, false},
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
		want nefergui.Modifiers
	}{
		{0, 0},
		{wayland.ModShift, nefergui.ModShift},
		{wayland.ModCtrl, nefergui.ModCtrl},
		{wayland.ModAlt, nefergui.ModAlt},
		{wayland.ModSuper, nefergui.ModSuper},
		{wayland.ModCapsLock, nefergui.ModCapsLock},
		{wayland.ModNumLock, nefergui.ModNumLock},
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
	assert.Equal(t, nefergui.Input{
		Kind: nefergui.InputKey, Keysym: 0x61, Text: text, Pressed: true, Repeat: true,
		Modifiers: nefergui.ModShift | nefergui.ModCtrl | nefergui.ModAlt | nefergui.ModSuper |
			nefergui.ModCapsLock | nefergui.ModNumLock,
	}, got)
	assert.Same(t, &text[0], &got.Text[0], "Text aliases the event")

	rel := wayland.KeyEvent{Keysym: 0x61}
	assert.Equal(t, nefergui.Input{Kind: nefergui.InputKey, Keysym: 0x61}, KeyInput(&rel))
}

func TestAxisSource(t *testing.T) {
	tests := []struct {
		in   wayland.AxisSource
		want nefergui.AxisSource
	}{
		{wayland.AxisSourceUnknown, nefergui.AxisSourceUnknown},
		{wayland.AxisSourceWheel, nefergui.AxisSourceWheel},
		{wayland.AxisSourceFinger, nefergui.AxisSourceFinger},
		{wayland.AxisSourceContinuous, nefergui.AxisSourceContinuous},
		{wayland.AxisSourceWheelTilt, nefergui.AxisSourceWheelTilt},
		{99, nefergui.AxisSourceUnknown},
	}
	for _, tt := range tests {
		assert.Equal(t, tt.want, AxisSource(tt.in), "source %d", tt.in)
	}
}

func TestCursor(t *testing.T) {
	tests := []struct {
		in   nefergui.Cursor
		want wayland.CursorShape
	}{
		{nefergui.CursorDefault, wayland.CursorDefault},
		{nefergui.CursorPointer, wayland.CursorPointer},
		{nefergui.CursorText, wayland.CursorText},
		{nefergui.CursorNotAllowed, wayland.CursorNotAllowed},
		{nefergui.CursorColResize, wayland.CursorColResize},
		{nefergui.CursorRowResize, wayland.CursorRowResize},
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
	base := nefergui.RendererConfig{MainDevice: 1, Formats: []nefergui.Format{{FourCC: 1}}, Styles: "app.css", Transparent: true}
	got := RendererConfig(fb, base)
	assert.Equal(t, nefergui.RendererConfig{MainDevice: 0xe280, Styles: "app.css", Transparent: true, Formats: []nefergui.Format{
		{FourCC: 0x34325241, Modifier: 0}, {FourCC: 0x34325258, Modifier: 0x0100000000000001}, {FourCC: 0x34325241, Modifier: 7},
	}}, got)
	assert.Equal(t, []nefergui.Format{{FourCC: 1}}, base.Formats, "base is not modified")
	fb.Formats[0].FourCC = 0
	assert.Equal(t, uint32(0x34325241), got.Formats[0].FourCC, "formats are copied")
}

func TestAllocConverters(t *testing.T) {
	pev := wayland.PointerEvent{Kind: wayland.PointerAxis, DX: 1, DY: 2, Source: wayland.AxisSourceFinger}
	kev := wayland.KeyEvent{Keysym: 0x61, Text: []byte("a"), Modifiers: wayland.ModShift | wayland.ModNumLock}
	var sink nefergui.Input
	var shape wayland.CursorShape
	allocs := testing.AllocsPerRun(100, func() {
		sink, _ = PointerInput(&pev, 2, nefergui.ModCtrl)
		sink = KeyInput(&kev)
		sink.Modifiers |= Modifiers(wayland.ModCapsLock)
		sink.Source = AxisSource(wayland.AxisSourceWheel)
		shape = Cursor(nefergui.CursorText)
	})
	assert.Zero(t, allocs)
	_, _ = sink, shape
}
