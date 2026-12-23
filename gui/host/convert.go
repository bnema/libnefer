package host

import (
	"time"

	nefergui "bnema.dev/libnefer/gui"
	"bnema.dev/libnefer/wayland"
)

// modBits pairs each wayland modifier bit with its NeferGUI bit.
var modBits = [...]struct {
	from wayland.Modifiers
	to   nefergui.Modifiers
}{
	{wayland.ModShift, nefergui.ModShift},
	{wayland.ModCtrl, nefergui.ModCtrl},
	{wayland.ModAlt, nefergui.ModAlt},
	{wayland.ModSuper, nefergui.ModSuper},
	{wayland.ModCapsLock, nefergui.ModCapsLock},
	{wayland.ModNumLock, nefergui.ModNumLock},
}

// Modifiers converts a wayland modifier set, lock bits included. Unknown
// bits are dropped.
func Modifiers(m wayland.Modifiers) nefergui.Modifiers {
	var out nefergui.Modifiers
	for _, b := range modBits {
		if m&b.from != 0 {
			out |= b.to
		}
	}
	return out
}

// AxisSource converts a scroll device kind. An unknown value maps to
// [nefergui.AxisSourceUnknown].
func AxisSource(s wayland.AxisSource) nefergui.AxisSource {
	switch s {
	case wayland.AxisSourceWheel:
		return nefergui.AxisSourceWheel
	case wayland.AxisSourceFinger:
		return nefergui.AxisSourceFinger
	case wayland.AxisSourceContinuous:
		return nefergui.AxisSourceContinuous
	case wayland.AxisSourceWheelTilt:
		return nefergui.AxisSourceWheelTilt
	}
	return nefergui.AxisSourceUnknown
}

// Cursor converts the shape a NeferGUI frame wants. An unknown shape maps to
// [wayland.CursorDefault].
func Cursor(c nefergui.Cursor) wayland.CursorShape {
	switch c {
	case nefergui.CursorPointer:
		return wayland.CursorPointer
	case nefergui.CursorText:
		return wayland.CursorText
	case nefergui.CursorNotAllowed:
		return wayland.CursorNotAllowed
	case nefergui.CursorColResize:
		return wayland.CursorColResize
	case nefergui.CursorRowResize:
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
func PointerInput(ev *wayland.PointerEvent, zoom float64, mods nefergui.Modifiers) (nefergui.Input, bool) {
	if zoom <= 0 {
		zoom = 1
	}
	in := nefergui.Input{X: ev.X / zoom, Y: ev.Y / zoom}
	switch ev.Kind {
	case wayland.PointerEnter, wayland.PointerMotion:
		in.Kind = nefergui.InputPointerMotion
	case wayland.PointerLeave:
		in.Kind = nefergui.InputPointerLeave
	case wayland.PointerButton:
		in.Kind, in.Button, in.Pressed = nefergui.InputPointerRelease, ev.Button, ev.Pressed
		if ev.Pressed {
			in.Kind, in.Modifiers = nefergui.InputPointerPress, mods
		}
	case wayland.PointerAxis:
		in.Kind = nefergui.InputPointerAxis
		in.Source = AxisSource(ev.Source)
		in.DX, in.DY = ev.DX/zoom, ev.DY/zoom
		if in.Source == nefergui.AxisSourceWheel || in.Source == nefergui.AxisSourceWheelTilt {
			in.DX, in.DY = ev.DX, ev.DY
		}
		in.Value120X, in.Value120Y = ev.Value120X, ev.Value120Y
		in.StopX, in.StopY = ev.StopX, ev.StopY
		in.Time = time.Duration(ev.Time) * time.Millisecond
	default:
		return nefergui.Input{}, false
	}
	return in, true
}

// KeyInput converts a key event. Text aliases ev.Text: it is valid only
// during the call that receives the event.
func KeyInput(ev *wayland.KeyEvent) nefergui.Input {
	return nefergui.Input{
		Kind:      nefergui.InputKey,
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
func RendererConfig(fb *wayland.Feedback, base nefergui.RendererConfig) nefergui.RendererConfig {
	base.MainDevice = fb.MainDevice
	base.Formats = make([]nefergui.Format, len(fb.Formats))
	for i, f := range fb.Formats {
		base.Formats[i] = nefergui.Format{FourCC: f.FourCC, Modifier: f.Modifier}
	}
	return base
}
