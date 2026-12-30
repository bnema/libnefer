package css

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestParseTransitions(t *testing.T) {
	style := func(value string) *Style {
		return Compile(Sheet{}, Parse("a { transition: "+value+" }")).Compute(&Element{Type: "a"}, nil).Style
	}
	s := style("background-color 120ms ease-in 30ms, color .2s linear")
	require.Equal(t, 120*time.Millisecond, s.Of(PaintBackground).Duration)
	require.Equal(t, 30*time.Millisecond, s.Of(PaintBackground).Delay)
	require.InDelta(t, 0.3154, s.Of(PaintBackground).Ease(0.5), 1e-4)
	require.Equal(t, 200*time.Millisecond, s.Of(PaintColor).Duration)
	require.Zero(t, s.Of(PaintOpacity).Duration)

	s = style("all 1s, opacity 2s spring(0.3)")
	require.Equal(t, time.Second, s.Of(PaintShadows).Duration)
	require.True(t, s.Of(PaintOpacity).Springy)
	require.Equal(t, 0.3, s.Of(PaintOpacity).Bounce)
	require.Equal(t, time.Second, style("1s").Of(PaintColor).Duration, "all without a name")
	require.InDelta(t, 0.8024, style("1s cubic-bezier(.25, .1, .25, 1)").Of(PaintColor).Ease(0.5), 1e-4)
	require.Equal(t, 0.5, style("1s steps(2)").Of(PaintColor).Ease(0.7))
	require.Empty(t, style("none").Transitions)

	require.Equal(t, 5*time.Second, style("color 5000ms").Of(PaintColor).Duration)

	for _, wrong := range []string{"", "color", "width 1s", "1s 1s 1s", "-1s", "1", "1s ease linear", "1s cubic-bezier(2,0,0,1)", "1s cubic-bezier(0,0)", "1s spring(3)", "1s steps(0)", "1s spring(x)", "color 1s,", "9999s", "1s nope("} {
		require.Empty(t, style(wrong).Transitions, wrong)
	}
}

func TestTransitionOfAVariable(t *testing.T) {
	s := Compile(Sheet{}, Parse("a { --fast: 90ms; transition: color var(--fast) } a b { }"))
	a := s.Compute(&Element{Type: "a"}, nil)
	require.Equal(t, 90*time.Millisecond, a.Style.Of(PaintColor).Duration)
	require.Empty(t, s.Compute(&Element{Type: "b"}, a).Style.Transitions, "not inherited")
}

func TestMix(t *testing.T) {
	red, clear := Color{R: 1, A: 1}, Color{}
	require.Equal(t, Color{R: 1, A: 0.5}, mixColor(clear, red, 0.5), "red all the way")
	require.Equal(t, Color{R: 0.5, B: 0.5, A: 1}, mixColor(red, Color{B: 1, A: 1}, 0.5))
	require.Equal(t, red, mixColor(red, red, 1.4))
	px := func(v float64) Length { return Length{Value: v, Unit: "px"} }
	require.Equal(t, px(5), mixLength(px(0), px(10), 0.5))
	require.Equal(t, Length{Value: 25, Unit: "%"}, mixLength(px(0), Length{Value: 50, Unit: "%"}, 0.5))
	require.Equal(t, px(4), mixLength(px(4), Length{Value: 50, Unit: "%"}, 0.4))
	require.Zero(t, mixSize(px(1), px(0), 1.5).Value)
	a := []Shadow{{Y: px(4), Blur: px(8), Color: red}}
	require.Equal(t, []Shadow{{X: Length{}, Y: px(2), Blur: px(4), Color: Color{R: 1, A: 0.5}}}, mixShadows(nil, nil, a, 0.5))
	inset := []Shadow{{Inset: true}}
	require.Equal(t, inset, mixShadows(nil, a, inset, 0.2))
	p, from, to := Paint{}, Paint{Opacity: 0, Accent: red}, Paint{Opacity: 1, Accent: red}
	p.Mix(&from, &to, PaintOpacity, 1.2, nil)
	require.Equal(t, 1.0, p.Opacity)
	require.True(t, from.Same(&to, PaintAccent))
	require.False(t, from.Same(&to, PaintOpacity))
}
