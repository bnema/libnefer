package motion

import "math"

// Look is how something is drawn compared to its place in the layout, which
// does not change. Start from [Still] and change fields.
type Look struct {
	Opacity          float64
	X, Y             float64 // moved by, in logical pixels
	ScaleX, ScaleY   float64
	OriginX, OriginY float64 // point that scaling keeps, in parts of the box
	Cut              Cut
	Blur             float64 // radius, in logical pixels
}

// Cut is what is hidden from each side, in parts of the box: 0 nothing, 1 all.
type Cut struct{ Top, Right, Bottom, Left float64 }

// Still is the natural look.
var Still = Look{Opacity: 1, ScaleX: 1, ScaleY: 1, OriginX: 0.5, OriginY: 0.5}

// Box is the size of what an effect applies to, in logical pixels.
type Box struct{ W, H float64 }

// Effect is the look at a step of a transition: t is 1 in the natural state and
// 0 when it is gone. An entrance goes from 0 to 1 and an exit from 1 to 0. t can
// leave that range when the timing overshoots. Any function can be one:
//
//	drop := func(t float64, b motion.Box) motion.Look {
//		l := motion.Still
//		l.Opacity, l.Y = t, (t-1)*b.H
//		return l
//	}
type Effect func(t float64, b Box) Look

// Side is a side of a box.
type Side uint8

const (
	Left Side = iota
	Right
	Top
	Bottom
)

// Fade changes the opacity.
func Fade() Effect {
	return func(t float64, _ Box) Look {
		l := Still
		l.Opacity = t
		return l
	}
}

// Fly comes from x, y logical pixels away.
func Fly(x, y float64) Effect {
	return func(t float64, _ Box) Look {
		l := Still
		l.X, l.Y = (1-t)*x, (1-t)*y
		return l
	}
}

// Push comes from side, from as far as its own size.
func Push(side Side) Effect {
	return func(t float64, b Box) Look {
		l := Still
		switch side {
		case Left:
			l.X = (t - 1) * b.W
		case Right:
			l.X = (1 - t) * b.W
		case Top:
			l.Y = (t - 1) * b.H
		case Bottom:
			l.Y = (1 - t) * b.H
		}
		return l
	}
}

// Slide comes out of side as from behind an edge: it moves, and what is beyond
// its place is hidden.
func Slide(side Side) Effect {
	push := Push(side)
	return func(t float64, b Box) Look {
		l := push(t, b)
		l.Cut = cut(side, 1-t)
		return l
	}
}

// Wipe uncovers it from side, without moving it.
func Wipe(side Side) Effect {
	return func(t float64, _ Box) Look {
		l := Still
		l.Cut = cut(opposite(side), 1-t)
		return l
	}
}

// Scale grows from the size start, 0 for a point.
func Scale(start float64) Effect {
	return func(t float64, _ Box) Look {
		l := Still
		l.ScaleX = start + (1-start)*t
		l.ScaleY = l.ScaleX
		return l
	}
}

// Fold opens from a line: an upright one with sideways, else a level one.
func Fold(sideways bool) Effect {
	return func(t float64, _ Box) Look {
		l := Still
		if sideways {
			l.ScaleX = t
		} else {
			l.ScaleY = t
		}
		return l
	}
}

// Blur comes into focus from that radius, in logical pixels.
func Blur(radius float64) Effect {
	return func(t float64, _ Box) Look {
		l := Still
		l.Blur = max(0, (1-t)*radius)
		return l
	}
}

// From returns e with another point that scaling keeps, in parts of the box:
// 0, 0 is the top left corner.
func From(x, y float64, e Effect) Effect {
	return func(t float64, b Box) Look {
		l := e(t, b)
		l.OriginX, l.OriginY = x, y
		return l
	}
}

// Combine applies effects together. The first that scales gives the origin.
func Combine(effects ...Effect) Effect {
	return func(t float64, b Box) Look {
		l := Still
		for _, e := range effects {
			l = l.With(e(t, b))
		}
		return l
	}
}

// With returns both looks together. The first that scales gives the origin.
func (l Look) With(m Look) Look {
	if l.ScaleX == 1 && l.ScaleY == 1 {
		l.OriginX, l.OriginY = m.OriginX, m.OriginY
	}
	l.Opacity *= m.Opacity
	l.X, l.Y = l.X+m.X, l.Y+m.Y
	l.ScaleX, l.ScaleY = l.ScaleX*m.ScaleX, l.ScaleY*m.ScaleY
	l.Cut = Cut{max(l.Cut.Top, m.Cut.Top), max(l.Cut.Right, m.Cut.Right), max(l.Cut.Bottom, m.Cut.Bottom), max(l.Cut.Left, m.Cut.Left)}
	l.Blur = math.Hypot(l.Blur, m.Blur) // as one blur after the other
	return l
}

func opposite(s Side) Side { return s ^ 1 }

// cut hides a part from side.
func cut(side Side, part float64) (c Cut) {
	part = min(max(part, 0), 1)
	switch side {
	case Left:
		c.Left = part
	case Right:
		c.Right = part
	case Top:
		c.Top = part
	case Bottom:
		c.Bottom = part
	}
	return c
}

// Phase is an effect and how it runs. Without an Effect, nothing is shown of it.
type Phase struct {
	Effect Effect
	Timing Timing
}

// Transition is how something comes and goes.
type Transition struct{ In, Out Phase }

// Both comes and goes in the same way.
func Both(e Effect, t Timing) Transition { return Transition{Phase{e, t}, Phase{e, t}} }
