package motion

import "math"

// Easing maps the elapsed part of a change, from 0 to 1, to how far the value
// is: 0 at 0 and 1 at 1. In between it may leave that range, to overshoot. Any
// function that does this can be used.
type Easing func(t float64) float64

// in, out and inOut make the three forms of a curve from its accelerating one.
func out(t float64, in Easing) float64 { return 1 - in(1-t) }

func inOut(t float64, in Easing) float64 {
	if t < 0.5 {
		return in(2*t) / 2
	}
	return 1 - in(2-2*t)/2
}

// Linear keeps the same speed.
func Linear(t float64) float64 { return t }

// The curves whose name ends with In accelerate, with Out decelerate, and with
// InOut do both.

func QuadIn(t float64) float64     { return t * t }
func QuadOut(t float64) float64    { return out(t, QuadIn) }
func QuadInOut(t float64) float64  { return inOut(t, QuadIn) }
func CubicIn(t float64) float64    { return t * t * t }
func CubicOut(t float64) float64   { return out(t, CubicIn) }
func CubicInOut(t float64) float64 { return inOut(t, CubicIn) }
func QuartIn(t float64) float64    { return t * t * t * t }
func QuartOut(t float64) float64   { return out(t, QuartIn) }
func QuartInOut(t float64) float64 { return inOut(t, QuartIn) }
func QuintIn(t float64) float64    { return t * t * t * t * t }
func QuintOut(t float64) float64   { return out(t, QuintIn) }
func QuintInOut(t float64) float64 { return inOut(t, QuintIn) }
func SineIn(t float64) float64     { return 1 - math.Cos(t*math.Pi/2) }
func SineOut(t float64) float64    { return out(t, SineIn) }
func SineInOut(t float64) float64  { return inOut(t, SineIn) }
func CircIn(t float64) float64     { return 1 - math.Sqrt(max(0, 1-t*t)) }
func CircOut(t float64) float64    { return out(t, CircIn) }
func CircInOut(t float64) float64  { return inOut(t, CircIn) }

// ExpoIn starts very slowly.
func ExpoIn(t float64) float64 {
	if t <= 0 {
		return 0
	}
	return math.Exp2(10 * (t - 1))
}
func ExpoOut(t float64) float64   { return out(t, ExpoIn) }
func ExpoInOut(t float64) float64 { return inOut(t, ExpoIn) }

// BackIn first goes the other way.
func BackIn(t float64) float64 {
	const s = 1.70158 // a tenth of the way
	return t * t * ((s+1)*t - s)
}
func BackOut(t float64) float64   { return out(t, BackIn) }
func BackInOut(t float64) float64 { return inOut(t, BackIn) }

// ElasticIn swings more and more.
func ElasticIn(t float64) float64 {
	if t <= 0 {
		return 0
	}
	return math.Sin(13*math.Pi/2*t) * math.Exp2(10*(t-1))
}
func ElasticOut(t float64) float64   { return out(t, ElasticIn) }
func ElasticInOut(t float64) float64 { return inOut(t, ElasticIn) }

// BounceIn bounces higher and higher.
func BounceIn(t float64) float64 { return 1 - BounceOut(1-t) }

// BounceOut falls, then bounces like a ball.
func BounceOut(t float64) float64 {
	const n, d = 7.5625, 2.75
	switch {
	case t < 1/d:
		return n * t * t
	case t < 2/d:
		t -= 1.5 / d
		return n*t*t + 0.75
	case t < 2.5/d:
		t -= 2.25 / d
		return n*t*t + 0.9375
	}
	t -= 2.625 / d
	return n*t*t + 0.984375
}
func BounceInOut(t float64) float64 { return inOut(t, BounceIn) }

// The curves of CSS, by their names there.
var (
	Ease      = CubicBezier(0.25, 0.1, 0.25, 1)
	EaseIn    = CubicBezier(0.42, 0, 1, 1)
	EaseOut   = CubicBezier(0, 0, 0.58, 1)
	EaseInOut = CubicBezier(0.42, 0, 0.58, 1)
)

// CubicBezier returns the curve of CSS cubic-bezier(). x1 and x2 are kept
// between 0 and 1. Make it once: each call allocates.
func CubicBezier(x1, y1, x2, y2 float64) Easing {
	x1, x2 = min(max(x1, 0), 1), min(max(x2, 0), 1)
	at := func(a, b, s float64) float64 {
		r := 1 - s
		return 3*r*r*s*a + 3*r*s*s*b + s*s*s
	}
	return func(t float64) float64 {
		if t <= 0 || t >= 1 {
			return min(max(t, 0), 1)
		}
		// x grows with s: halve the interval that holds t.
		lo, hi := 0.0, 1.0
		for range 40 {
			if mid := (lo + hi) / 2; at(x1, x2, mid) < t {
				lo = mid
			} else {
				hi = mid
			}
		}
		return at(y1, y2, (lo+hi)/2)
	}
}

// Steps returns a curve that jumps n times, the last time at the end.
func Steps(n int) Easing {
	count := float64(max(n, 1))
	return func(t float64) float64 { return math.Floor(min(max(t, 0), 1)*count) / count }
}
