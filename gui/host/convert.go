package host

import (
	"time"

	"bnema.dev/libnefer/gui"
	"bnema.dev/libnefer/wayland"
)

// modBits pairs each wayland modifier bit with its NeferGUI bit.
var modBits = [...]struct {
	from wayland.Modifiers
	to   gui.Modifiers
}{
	{wayland.ModShift, gui.ModShift},
	{wayland.ModCtrl, gui.ModCtrl},
	{wayland.ModAlt, gui.ModAlt},
	{wayland.ModSuper, gui.ModSuper},
	{wayland.ModCapsLock, gui.ModCapsLock},
	{wayland.ModNumLock, gui.ModNumLock},
}

// Modifiers converts a wayland modifier set, lock bits included. Unknown
// bits are dropped.
func Modifiers(m wayland.Modifiers) gui.Modifiers {
	var out gui.Modifiers
	for _, b := range modBits {
		if m&b.from != 0 {
			out |= b.to
		}
	}
	return out
}

// AxisSource converts a scroll device kind. An unknown value maps to
// [gui.AxisSourceUnknown].
func AxisSource(s wayland.AxisSource) gui.AxisSource {
	switch s {
	case wayland.AxisSourceWheel:
		return gui.AxisSourceWheel
	case wayland.AxisSourceFinger:
		return gui.AxisSourceFinger
	case wayland.AxisSourceContinuous:
		return gui.AxisSourceContinuous
	case wayland.AxisSourceWheelTilt:
		return gui.AxisSourceWheelTilt
	}
	return gui.AxisSourceUnknown
}

// Cursor converts the shape a NeferGUI frame wants. An unknown shape maps to
// [wayland.CursorDefault].
func Cursor(c gui.Cursor) wayland.CursorShape {
	switch c {
	case gui.CursorPointer:
		return wayland.CursorPointer
	case gui.CursorText:
		return wayland.CursorText
	case gui.CursorNotAllowed:
		return wayland.CursorNotAllowed
	case gui.CursorColResize:
		return wayland.CursorColResize
	case gui.CursorRowResize:
		return wayland.CursorRowResize
	}
	return wayland.CursorDefault
}

// PointerInput converts a pointer event to the zoomed logical space of a
// view. Positions and continuous scroll deltas are divided by zoom; wheel
// deltas and Value120 count notches and stay as they are. A press carries
// mods, since pointer events have no modifiers of their own. Stop-only axis
// frames are forwarded. It returns false for a kind NeferGUI does not take.
// A zoom <= 0 is treated as 1.
func PointerInput(ev *wayland.PointerEvent, zoom float64, mods gui.Modifiers) (gui.Input, bool) {
	if zoom <= 0 {
		zoom = 1
	}
	in := gui.Input{X: ev.X / zoom, Y: ev.Y / zoom}
	switch ev.Kind {
	case wayland.PointerEnter, wayland.PointerMotion:
		in.Kind = gui.InputPointerMotion
	case wayland.PointerLeave:
		in.Kind = gui.InputPointerLeave
	case wayland.PointerButton:
		in.Kind, in.Button, in.Pressed = gui.InputPointerRelease, ev.Button, ev.Pressed
		if ev.Pressed {
			in.Kind, in.Modifiers = gui.InputPointerPress, mods
		}
	case wayland.PointerAxis:
		in.Kind = gui.InputPointerAxis
		in.Source = AxisSource(ev.Source)
		in.DX, in.DY = ev.DX/zoom, ev.DY/zoom
		if in.Source == gui.AxisSourceWheel || in.Source == gui.AxisSourceWheelTilt {
			in.DX, in.DY = ev.DX, ev.DY
		}
		in.Value120X, in.Value120Y = ev.Value120X, ev.Value120Y
		in.StopX, in.StopY = ev.StopX, ev.StopY
		in.Time = time.Duration(ev.Time) * time.Millisecond
	default:
		return gui.Input{}, false
	}
	return in, true
}

// KeyInput converts a key event. Text aliases ev.Text: it is valid only
// during the call that receives the event.
func KeyInput(ev *wayland.KeyEvent) gui.Input {
	return gui.Input{
		Kind:      gui.InputKey,
		Keysym:    ev.Keysym,
		Text:      ev.Text,
		Pressed:   ev.Pressed,
		Repeat:    ev.Repeat,
		Modifiers: Modifiers(ev.Modifiers),
	}
}

// RendererConfig returns base with the main device and formats of fb. The
// formats are copied into a new slice, so the result stays valid after later
// feedback rounds.
func RendererConfig(fb *wayland.Feedback, base gui.RendererConfig) gui.RendererConfig {
	base.MainDevice = fb.MainDevice
	base.Formats = make([]gui.Format, len(fb.Formats))
	for i, f := range fb.Formats {
		base.Formats[i] = gui.Format{FourCC: f.FourCC, Modifier: f.Modifier}
	}
	return base
}
