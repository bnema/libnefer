// Package motion computes animations: easing curves, springs, values that go to
// a target, and effects. It draws nothing and reads no clock: the caller gives
// the time.
package motion

import (
	"math"
	"time"
)

// Timing is how a change runs: along a curve ([Tween]) or as a spring
// ([Spring]). The zero value is immediate.
type Timing struct {
	Delay    time.Duration
	Duration time.Duration
	Ease     Easing  // of a curve; nil is CubicOut
	Bounce   float64 // of a spring
	Springy  bool    // it is a spring
}

// Tween follows a curve for exactly d. A nil ease is CubicOut.
func Tween(d time.Duration, ease Easing) Timing { return Timing{Duration: d, Ease: ease} }

// Spring moves like a spring that takes about d. bounce is 0 for no overshoot,
// up to 1 for more and more of it; below 0 the end is slower. The movement
// fades out a little after d.
func Spring(d time.Duration, bounce float64) Timing {
	return Timing{Duration: d, Bounce: bounce, Springy: true}
}

// After returns the same timing, starting d later.
func (t Timing) After(d time.Duration) Timing {
	t.Delay += d
	return t
}

// DefaultPrecision is the distance from its target at which a spring stops,
// when Value.Precision is 0.
const DefaultPrecision = 0.001

// Value is a number that moves to its target. A new target can be given at any
// time: the value goes on from where it is, at the speed it has. The zero Value
// rests at 0. It never allocates.
type Value struct {
	// Precision is the distance from the target at which a spring stops: a
	// hundredth of a pixel for a position, for example.
	Precision float64

	from, to float64
	speed    float64 // at the start, per second
	start    time.Time
	timing   Timing
	end      time.Duration // from start, the delay included
	moving   bool
}

// Set puts the value at rest at x, and stops any movement.
func (v *Value) Set(x float64) { *v = Value{Precision: v.Precision, from: x, to: x} }

// Target is where the value goes, or rests.
func (v *Value) Target() float64 { return v.to }

// Moving reports whether the value still changes after now.
func (v *Value) Moving(now time.Time) bool { return v.moving && now.Sub(v.start) < v.end }

// To goes to x from now on. It does nothing when x is the target already. A
// movement with a delay first stops where it is.
func (v *Value) To(x float64, t Timing, now time.Time) {
	if x == v.to {
		return
	}
	v.Launch(x, v.Speed(now), t, now)
}

// Launch is To with a speed, per second, such as that of a finger that lets go. A
// target that is not a finite number is ignored.
func (v *Value) Launch(x, speed float64, t Timing, now time.Time) {
	if !finite(x) {
		return
	}
	if !finite(speed) {
		speed = 0
	}
	from := v.At(now)
	if t.Duration <= 0 && t.Delay <= 0 {
		v.Set(x)
		return
	}
	if t.Delay > 0 {
		speed = 0
	}
	if t.Ease == nil {
		t.Ease = CubicOut
	}
	v.from, v.to, v.speed, v.start, v.timing, v.moving = from, x, speed, now, t, true
	v.end = max(0, t.Delay) + max(0, t.Duration)
	if t.Springy && t.Duration > 0 {
		v.end = max(0, t.Delay) + v.settle()
	}
}

// Shift moves the value and its target by d, without a change of its movement.
func (v *Value) Shift(d float64) { v.from, v.to = v.from+d, v.to+d }

// At returns the value at now.
func (v *Value) At(now time.Time) float64 {
	x, _ := v.sample(now)
	return x
}

// Speed returns how fast the value changes at now, per second.
func (v *Value) Speed(now time.Time) float64 {
	_, speed := v.sample(now)
	return speed
}

func (v *Value) sample(now time.Time) (x, speed float64) {
	if !v.Moving(now) {
		return v.to, 0
	}
	t := (now.Sub(v.start) - max(0, v.timing.Delay)).Seconds()
	switch {
	case t < 0 || v.timing.Duration <= 0:
		return v.from, 0
	case v.timing.Springy:
		return v.spring(t)
	}
	return v.tween(t)
}

// tween follows the curve. What the speed at the start has more or less than
// that of the curve fades out along it, so that an interruption does not show.
func (v *Value) tween(t float64) (x, speed float64) {
	const h = 1e-4 // to measure a slope
	d := v.timing.Duration.Seconds()
	way, ease := v.to-v.from, v.timing.Ease
	extra := 0.0
	if v.speed != 0 {
		slope := min(max((ease(h)-ease(0))/h, -8), 8) // some curves start upright
		extra = v.speed*d - way*slope
	}
	at := func(p float64) float64 { return v.from + way*ease(p) + extra*p*(1-p)*(1-p) }
	p := min(t/d, 1)
	lo, hi := max(p-h, 0), min(p+h, 1)
	return at(p), (at(hi) - at(lo)) / (hi - lo) / d
}

// oscillator returns the angular frequency and the damping ratio of the spring.
func (v *Value) oscillator() (w, ratio float64) {
	w = 2 * math.Pi / v.timing.Duration.Seconds()
	if b := v.timing.Bounce; b < 0 {
		return w, 1 / (1 + max(b, -0.9))
	} else {
		return w, 1 - min(b, 0.95)
	}
}

// critical is how close to 1 a damping ratio is taken for it: the other
// formulas divide by the difference.
const critical = 1e-4

// spring is the exact movement of a damped spring, whatever the frame rate.
func (v *Value) spring(t float64) (x, speed float64) {
	w, ratio := v.oscillator()
	x0, v0 := v.from-v.to, v.speed
	switch {
	case math.Abs(ratio-1) < critical:
		c, e := v0+w*x0, math.Exp(-w*t)
		return v.to + (x0+c*t)*e, (c - w*(x0+c*t)) * e
	case ratio < 1:
		decay, wd := ratio*w, w*math.Sqrt(1-ratio*ratio)
		c, e := (v0+decay*x0)/wd, math.Exp(-decay*t)
		sin, cos := math.Sincos(wd * t)
		return v.to + (x0*cos+c*sin)*e, ((c*wd-decay*x0)*cos - (x0*wd+decay*c)*sin) * e
	}
	root := math.Sqrt(ratio*ratio - 1)
	r1, r2 := -w*(ratio-root), -w*(ratio+root)
	c2 := (v0 - r1*x0) / (r2 - r1)
	c1 := x0 - c2
	e1, e2 := math.Exp(r1*t), math.Exp(r2*t)
	return v.to + c1*e1 + c2*e2, c1*r1*e1 + c2*r2*e2
}

// settle returns when the spring stays within Precision of its target.
func (v *Value) settle() time.Duration {
	near := v.Precision
	if near <= 0 {
		near = DefaultPrecision
	}
	w, ratio := v.oscillator()
	x0, v0 := v.from-v.to, v.speed
	var most, decay float64 // the distance is under most·e^(-decay·t)
	switch {
	case math.Abs(ratio-1) < critical:
		// (|x0| + c·t)·e^(-wt), where c·t ≤ (2c/w)·e^(wt/2)/e.
		most, decay = math.Abs(x0)+2*math.Abs(v0+w*x0)/(w*math.E), w/2
		// That bound is loose: come closer to the end from there.
		c, t := math.Abs(v0+w*x0), math.Log(max(most/near, 1))/decay
		for range 8 {
			t = math.Log(max((math.Abs(x0)+c*t)/near, 1)) / w
		}
		return seconds(t)
	case ratio < 1:
		decay = ratio * w
		most = math.Hypot(x0, (v0+decay*x0)/(w*math.Sqrt(1-ratio*ratio)))
	default:
		root := math.Sqrt(ratio*ratio - 1)
		r1, r2 := -w*(ratio-root), -w*(ratio+root)
		c2 := (v0 - r1*x0) / (r2 - r1)
		most, decay = math.Abs(x0-c2)+math.Abs(c2), -r1
	}
	return seconds(math.Log(max(most/near, 1)) / decay)
}

func finite(x float64) bool { return !math.IsNaN(x) && !math.IsInf(x, 0) }

func seconds(s float64) time.Duration { return time.Duration(s * float64(time.Second)) }
