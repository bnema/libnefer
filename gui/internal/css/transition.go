package css

import (
	"math"
	"strings"
	"time"

	"bnema.dev/libnefer/gui/motion"
)

// Paint is what of a style can change without another layout: the properties of
// a transition.
type Paint struct {
	Color, Background, Outline, Accent Color
	Border                             ColorSides
	Opacity                            float64
	Radius                             Radii
	Shadows                            []Shadow
}

// PaintProperty is one property of Paint.
type PaintProperty uint8

const (
	PaintColor PaintProperty = iota
	PaintBackground
	PaintOutline
	PaintAccent
	PaintBorder
	PaintOpacity
	PaintRadius
	PaintShadows
	PaintProperties
)

// Transition is how some properties change.
type Transition struct {
	properties uint16 // bits by PaintProperty
	Timing     motion.Timing
}

// Of returns how a property changes: the last one that names it counts. The zero
// Timing is at once.
func (s *Style) Of(p PaintProperty) (t motion.Timing) {
	for i := range s.Transitions {
		if s.Transitions[i].properties&(1<<p) != 0 {
			t = s.Transitions[i].Timing
		}
	}
	return t
}

var paintNames = map[string]uint16{
	"all": 1<<PaintProperties - 1, "color": 1 << PaintColor, "background": 1 << PaintBackground, "background-color": 1 << PaintBackground,
	"outline-color": 1 << PaintOutline, "accent-color": 1 << PaintAccent, "border-color": 1 << PaintBorder, "opacity": 1 << PaintOpacity,
	"border-radius": 1 << PaintRadius, "box-shadow": 1 << PaintShadows,
}

var curves = map[string]motion.Easing{
	"linear": motion.Linear, "ease": motion.Ease, "ease-in": motion.EaseIn, "ease-out": motion.EaseOut, "ease-in-out": motion.EaseInOut,
}

// parseTransitions reads a list of: property duration [curve] [delay].
func parseTransitions(s string) (all []Transition, ok bool) {
	if strings.EqualFold(s, "none") {
		return nil, true
	}
	for _, part := range splitTopLevel(s) {
		t, times, curve := Transition{Timing: motion.Tween(0, motion.Ease)}, 0, false
		for _, x := range fields(strings.ToLower(part)) {
			if d, isTime := duration(x); isTime {
				switch times++; {
				case times == 1 && d >= 0:
					t.Timing.Duration = d
				case times == 2 && d >= 0:
					t.Timing.Delay = d
				default:
					return nil, false
				}
				continue
			}
			if names := paintNames[x]; names != 0 && t.properties == 0 {
				t.properties = names
				continue
			}
			if curve || !setCurve(&t.Timing, x) {
				return nil, false
			}
			curve = true
		}
		if times == 0 {
			return nil, false
		}
		if t.properties == 0 {
			t.properties = paintNames["all"]
		}
		all = append(all, t)
	}
	return all, len(all) > 0
}

func duration(s string) (time.Duration, bool) {
	unit, number := time.Second, strings.TrimSuffix(s, "s")
	if milli, ok := strings.CutSuffix(s, "ms"); ok {
		unit, number = time.Millisecond, milli
	}
	v, ok := finite(number)
	v *= float64(unit)
	return time.Duration(v), ok && number != s && math.Abs(v) <= float64(time.Hour)
}

// setCurve reads a curve of CSS, or spring() with the bounce of motion.Spring.
func setCurve(t *motion.Timing, s string) bool {
	if ease := curves[s]; ease != nil {
		t.Ease = ease
		return true
	}
	name, list, ok := strings.Cut(strings.TrimSuffix(s, ")"), "(")
	if !ok || !strings.HasSuffix(s, ")") {
		return false
	}
	var v []float64
	for _, one := range strings.Split(list, ",") {
		x, ok := finite(strings.TrimSpace(one))
		if !ok {
			return false
		}
		v = append(v, x)
	}
	switch {
	case name == "cubic-bezier" && len(v) == 4 && v[0] >= 0 && v[0] <= 1 && v[2] >= 0 && v[2] <= 1:
		t.Ease = motion.CubicBezier(v[0], v[1], v[2], v[3])
	case name == "steps" && len(v) == 1 && v[0] >= 1 && v[0] <= 1000:
		t.Ease = motion.Steps(int(v[0]))
	case name == "spring" && len(v) == 1 && v[0] >= -1 && v[0] <= 1:
		t.Springy, t.Bounce = true, v[0]
	default:
		return false
	}
	return true
}

// Paint returns what of s a transition can change.
func (s *Style) Paint() Paint {
	return Paint{Color: s.Color, Background: s.BackgroundColor, Outline: s.OutlineColor, Accent: s.AccentColor, Border: s.BorderColor, Opacity: s.Opacity, Radius: s.BorderRadius, Shadows: s.BoxShadow}
}

// SetPaint is the opposite of Paint.
func (s *Style) SetPaint(p Paint) {
	s.Color, s.BackgroundColor, s.OutlineColor, s.AccentColor, s.BorderColor = p.Color, p.Background, p.Outline, p.Accent, p.Border
	s.Opacity, s.BorderRadius, s.BoxShadow = p.Opacity, p.Radius, p.Shadows
}

// Same reports whether a property is the same in both.
func (p *Paint) Same(q *Paint, one PaintProperty) bool {
	switch one {
	case PaintColor:
		return p.Color == q.Color
	case PaintBackground:
		return p.Background == q.Background
	case PaintOutline:
		return p.Outline == q.Outline
	case PaintAccent:
		return p.Accent == q.Accent
	case PaintBorder:
		return p.Border == q.Border
	case PaintOpacity:
		return p.Opacity == q.Opacity
	case PaintRadius:
		return p.Radius == q.Radius
	}
	if len(p.Shadows) != len(q.Shadows) {
		return false
	}
	for i := range p.Shadows {
		if p.Shadows[i] != q.Shadows[i] {
			return false
		}
	}
	return true
}

// Mix sets a property to what it is at t between those of a, at 0, and b, at 1. A
// curve can go beyond. shadows is storage for those.
func (p *Paint) Mix(a, b *Paint, one PaintProperty, t float64, shadows []Shadow) {
	switch one {
	case PaintColor:
		p.Color = mixColor(a.Color, b.Color, t)
	case PaintBackground:
		p.Background = mixColor(a.Background, b.Background, t)
	case PaintOutline:
		p.Outline = mixColor(a.Outline, b.Outline, t)
	case PaintAccent:
		p.Accent = mixColor(a.Accent, b.Accent, t)
	case PaintBorder:
		p.Border = ColorSides{mixColor(a.Border.Top, b.Border.Top, t), mixColor(a.Border.Right, b.Border.Right, t), mixColor(a.Border.Bottom, b.Border.Bottom, t), mixColor(a.Border.Left, b.Border.Left, t)}
	case PaintOpacity:
		p.Opacity = min(max(mix(a.Opacity, b.Opacity, t), 0), 1)
	case PaintRadius:
		p.Radius = Radii{mixSize(a.Radius.TopLeft, b.Radius.TopLeft, t), mixSize(a.Radius.TopRight, b.Radius.TopRight, t), mixSize(a.Radius.BottomRight, b.Radius.BottomRight, t), mixSize(a.Radius.BottomLeft, b.Radius.BottomLeft, t)}
	case PaintShadows:
		p.Shadows = mixShadows(shadows[:0], a.Shadows, b.Shadows, t)
	}
}

func mix(a, b, t float64) float64 { return a + (b-a)*t }

// mixColor mixes what is seen: a transparent color has no hue.
func mixColor(a, b Color, t float64) Color {
	alpha := min(max(mix(a.A, b.A, t), 0), 1)
	if alpha == 0 {
		return Color{}
	}
	part := func(x, y float64) float64 { return min(max(mix(x*a.A, y*b.A, t)/alpha, 0), 1) }
	return Color{R: part(a.R, b.R), G: part(a.G, b.G), B: part(a.B, b.B), A: alpha}
}

// mixLength mixes lengths of the same unit; others change halfway.
func mixLength(a, b Length, t float64) Length {
	if a.Value == 0 {
		a.Unit = b.Unit
	}
	if b.Value == 0 {
		b.Unit = a.Unit
	}
	if a.Unit != b.Unit {
		if t < 0.5 {
			return a
		}
		return b
	}
	return Length{Value: mix(a.Value, b.Value, t), Unit: a.Unit}
}

// mixSize is mixLength for what is never under 0.
func mixSize(a, b Length, t float64) Length {
	l := mixLength(a, b, t)
	l.Value = max(l.Value, 0)
	return l
}

func mixShadows(dst, a, b []Shadow, t float64) []Shadow {
	for i := range max(len(a), len(b)) {
		// One that is only on one side comes from nothing.
		var from, to Shadow
		switch {
		case i >= len(a):
			to = b[i]
			from.Inset = to.Inset
		case i >= len(b):
			from = a[i]
			to.Inset = from.Inset
		default:
			from, to = a[i], b[i]
		}
		if from.Inset != to.Inset {
			return append(dst[:0], b...)
		}
		dst = append(dst, Shadow{
			X: mixLength(from.X, to.X, t), Y: mixLength(from.Y, to.Y, t), Blur: mixSize(from.Blur, to.Blur, t), Spread: mixLength(from.Spread, to.Spread, t),
			Color: mixColor(from.Color, to.Color, t), Inset: to.Inset,
		})
	}
	return dst
}

// Restyled returns c with another style to draw. The styles of its descendants
// still come from c.
func (c *Computed) Restyled(s *Style) Computed {
	r := *c
	r.Style = s
	return r
}
