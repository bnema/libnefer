package motion

import (
	"math"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

var start = time.Unix(1000, 0)

func after(ms float64) time.Time { return start.Add(time.Duration(ms * float64(time.Millisecond))) }

func TestEasings(t *testing.T) {
	for name, ease := range map[string]Easing{
		"linear":  Linear,
		"quad in": QuadIn, "quad out": QuadOut, "quad in out": QuadInOut,
		"cubic in": CubicIn, "cubic out": CubicOut, "cubic in out": CubicInOut,
		"quart in": QuartIn, "quart out": QuartOut, "quart in out": QuartInOut,
		"quint in": QuintIn, "quint out": QuintOut, "quint in out": QuintInOut,
		"sine in": SineIn, "sine out": SineOut, "sine in out": SineInOut,
		"circ in": CircIn, "circ out": CircOut, "circ in out": CircInOut,
		"expo in": ExpoIn, "expo out": ExpoOut, "expo in out": ExpoInOut,
		"back in": BackIn, "back out": BackOut, "back in out": BackInOut,
		"elastic in": ElasticIn, "elastic out": ElasticOut, "elastic in out": ElasticInOut,
		"bounce in": BounceIn, "bounce out": BounceOut, "bounce in out": BounceInOut,
		"ease": Ease, "ease in": EaseIn, "ease out": EaseOut, "ease in out": EaseInOut,
		"steps": Steps(4), "no step": Steps(0),
	} {
		require.InDelta(t, 0, ease(0), 1e-9, name)
		require.InDelta(t, 1, ease(1), 1e-9, name)
		for i := range 101 {
			got := ease(float64(i) / 100)
			require.False(t, math.IsNaN(got) || math.IsInf(got, 0), name)
		}
	}
	require.Less(t, CubicIn(0.5), 0.5)
	require.Greater(t, CubicOut(0.5), 0.5)
	require.Less(t, BackIn(0.3), 0.0)
	require.Greater(t, BackOut(0.7), 1.0)
	require.Equal(t, 0.25, Steps(4)(0.49))
}

// The values of the curves in browsers.
func TestCubicBezier(t *testing.T) {
	require.InDelta(t, 0.8024, Ease(0.5), 1e-4)
	require.InDelta(t, 0.3154, EaseIn(0.5), 1e-4)
	require.InDelta(t, 0.6846, EaseOut(0.5), 1e-4)
	require.InDelta(t, 0.5, EaseInOut(0.5), 1e-9)
	straight := CubicBezier(0.3, 0.3, 0.6, 0.6)
	require.InDelta(t, 0.42, straight(0.42), 1e-9)
}

func timings() map[string]Timing {
	return map[string]Timing{
		"tween":  Tween(300*time.Millisecond, nil),
		"bezier": Tween(300*time.Millisecond, EaseInOut),
		"quint":  Tween(300*time.Millisecond, QuintOut),
		"expo":   Tween(300*time.Millisecond, ExpoOut),
		"calm":   Spring(300*time.Millisecond, 0),
		"bouncy": Spring(300*time.Millisecond, 0.4),
		"slow":   Spring(300*time.Millisecond, -0.4),
	}
}

func TestValueArrives(t *testing.T) {
	for name, timing := range timings() {
		var v Value
		v.Set(10)
		v.To(110, timing, start)
		require.InDelta(t, 10, v.At(start), 1e-9, name)
		require.True(t, v.Moving(start), name)
		last := v.At(start)
		for ms := 1.0; v.Moving(after(ms)); ms++ {
			require.Less(t, ms, 5000.0, "%s never stops", name)
			last = v.At(after(ms))
		}
		require.InDelta(t, 110, last, 0.02, "%s jumps at its end", name)
		require.Equal(t, 110.0, v.At(after(5000)), name)
		require.Zero(t, v.Speed(after(5000)), name)
	}
}

func TestSpringOvershoot(t *testing.T) {
	most := func(bounce float64) (most float64) {
		var v Value
		v.To(1, Spring(300*time.Millisecond, bounce), start)
		for ms := range 3000 {
			most = max(most, v.At(after(float64(ms))))
		}
		return most
	}
	require.LessOrEqual(t, most(-0.5), 1.0)
	require.LessOrEqual(t, most(0), 1.0)
	require.Greater(t, most(0.3), 1.01)
	require.Greater(t, most(0.6), most(0.3))
}

// A target given on the way changes neither the place nor the speed at once.
func TestInterruption(t *testing.T) {
	for first, a := range timings() {
		for second, b := range timings() {
			for _, target := range []float64{0, 40, 300} {
				var v Value
				v.To(100, a, start)
				at := after(80)
				x, speed := v.At(at), v.Speed(at)
				v.To(target, b, at)
				require.InDelta(t, x, v.At(at), 1e-9, "%s then %s", first, second)
				require.InDelta(t, speed, v.Speed(at), math.Abs(speed)*0.01+0.5, "%s then %s to %v", first, second, target)
				require.Equal(t, target, v.At(after(9000)))
			}
		}
	}
}

// The place at a time does not depend on the frames drawn before it.
func TestFrameRateDoesNotCount(t *testing.T) {
	for name, timing := range timings() {
		var often, once Value
		often.To(100, timing, start)
		once.To(100, timing, start)
		for ms := range 150 {
			often.At(after(float64(ms)))
		}
		require.Equal(t, once.At(after(150)), often.At(after(150)), name)
	}
}

func TestDelay(t *testing.T) {
	var v Value
	v.To(100, Tween(100*time.Millisecond, Linear).After(50*time.Millisecond), start)
	require.Zero(t, v.At(after(49)))
	require.InDelta(t, 50, v.At(after(100)), 1e-6)
	require.False(t, v.Moving(after(150)))
	v.Set(0)
	v.To(1, Timing{Delay: 50 * time.Millisecond}, start)
	require.Zero(t, v.At(after(49)))
	require.Equal(t, 1.0, v.At(after(50)))
}

func TestImmediate(t *testing.T) {
	var v Value
	v.To(5, Timing{}, start)
	require.Equal(t, 5.0, v.At(start))
	require.False(t, v.Moving(start))
}

func TestLaunch(t *testing.T) {
	var v Value
	v.Launch(0, 1000, Spring(300*time.Millisecond, 0), start)
	require.Greater(t, v.At(after(20)), 5.0, "it goes on with its speed first")
	require.Zero(t, v.At(after(5000)))
}

func TestNotANumber(t *testing.T) {
	var v Value
	v.Set(3)
	v.To(math.NaN(), Spring(time.Second, 0), start)
	require.False(t, v.Moving(start))
	require.Equal(t, 3.0, v.At(start))
	v.Launch(5, math.Inf(1), Spring(time.Second, 0), start)
	require.Equal(t, 5.0, v.At(after(9000)))
}

func TestSameTargetDoesNotRestart(t *testing.T) {
	var v Value
	v.To(100, Tween(100*time.Millisecond, Linear), start)
	v.To(100, Tween(100*time.Millisecond, Linear), after(50))
	require.InDelta(t, 80, v.At(after(80)), 1e-6)
}

func effects() map[string]Effect {
	return map[string]Effect{
		"fade": Fade(), "fly": Fly(10, 20), "scale": Scale(0.5), "blur": Blur(8),
		"fold": Fold(true), "fold level": Fold(false),
		"push": Push(Left), "slide": Slide(Bottom), "wipe": Wipe(Top),
		"from": From(0, 0, Scale(0)), "combined": Combine(Fade(), Fly(0, 8), Scale(0.9)),
	}
}

func TestEffectsEndStill(t *testing.T) {
	for name, e := range effects() {
		l := e(1, Box{200, 100})
		if name == "from" {
			l.OriginX, l.OriginY = Still.OriginX, Still.OriginY
		}
		require.Equal(t, Still, l, name)
		require.NotEqual(t, Still, e(0, Box{200, 100}), name)
	}
}

func TestSides(t *testing.T) {
	b := Box{200, 100}
	for side, want := range map[Side][2]float64{Left: {-200, 0}, Right: {200, 0}, Top: {0, -100}, Bottom: {0, 100}} {
		l := Push(side)(0, b)
		require.Equal(t, want, [2]float64{l.X, l.Y})
	}
	// What a slide shows stays in the box: the part beyond the edge is cut.
	require.Equal(t, Cut{Left: 0.75}, Slide(Left)(0.25, b).Cut)
	require.Equal(t, -150.0, Slide(Left)(0.25, b).X)
	require.Equal(t, Cut{Bottom: 0.75}, Slide(Bottom)(0.25, b).Cut)
	// A wipe from the left shows the left first.
	require.Equal(t, Cut{Right: 0.75}, Wipe(Left)(0.25, b).Cut)
	require.Equal(t, Cut{}, Slide(Left)(1.2, b).Cut, "an overshoot hides nothing")
}

func TestCombine(t *testing.T) {
	l := Combine(Fade(), From(0, 1, Scale(0.5)), Fly(10, 0), Fly(0, 4), Fade())(0.5, Box{100, 100})
	require.Equal(t, Look{Opacity: 0.25, X: 5, Y: 2, ScaleX: 0.75, ScaleY: 0.75, OriginY: 1}, l)
	require.Equal(t, Still, Combine()(0, Box{}))
}

func TestBoth(t *testing.T) {
	tr := Both(Fade(), Spring(time.Second, 0))
	require.Equal(t, tr.In.Timing.Duration, tr.Out.Timing.Duration)
	require.Zero(t, tr.Out.Effect(0, Box{}).Opacity)
}

func TestAllocations(t *testing.T) {
	var v Value
	combined := Combine(Fade(), Scale(0.9))
	n := testing.AllocsPerRun(100, func() {
		v.Set(0)
		v.To(1, Spring(time.Second, 0.2), start)
		v.To(2, Tween(time.Second, EaseOut), after(20))
		combined(v.At(after(40)), Box{10, 10})
	})
	require.Zero(t, n)
}
