package main

import (
	"math/rand/v2"
	"time"

	"bnema.dev/libnefer/gui"
	"bnema.dev/libnefer/gui/motion"
)

// effect is an entry of the catalogue. make reads the sliders.
type effect struct {
	name string
	make func(m *Model) motion.Effect
}

var catalogue = []effect{
	{"Fade", func(*Model) motion.Effect { return motion.Fade() }},
	{"Fly up", func(m *Model) motion.Effect { return motion.Fly(0, m.Distance) }},
	{"Fly sideways", func(m *Model) motion.Effect { return motion.Fly(-m.Distance, 0) }},
	{"Scale", func(m *Model) motion.Effect { return motion.Scale(m.Start) }},
	{"Scale from a corner", func(m *Model) motion.Effect { return motion.From(0, 0, motion.Scale(m.Start)) }},
	{"Slide left", func(*Model) motion.Effect { return motion.Slide(motion.Left) }},
	{"Slide right", func(*Model) motion.Effect { return motion.Slide(motion.Right) }},
	{"Slide down", func(*Model) motion.Effect { return motion.Slide(motion.Top) }},
	{"Slide up", func(*Model) motion.Effect { return motion.Slide(motion.Bottom) }},
	{"Push", func(*Model) motion.Effect { return motion.Push(motion.Right) }},
	{"Wipe", func(*Model) motion.Effect { return motion.Wipe(motion.Left) }},
	{"Fold", func(*Model) motion.Effect { return motion.Fold(true) }},
	{"Unroll", func(*Model) motion.Effect { return motion.From(0.5, 0, motion.Fold(false)) }},
	{"Blur", func(m *Model) motion.Effect { return motion.Blur(m.Blur) }},
	{"Custom: drop", drop},
}

// drop is an effect of this program: it falls, and gets thin on the way.
func drop(*Model) motion.Effect {
	return func(t float64, b motion.Box) motion.Look {
		l := motion.Still
		l.Y = (t - 1) * 1.5 * b.H
		l.ScaleX, l.ScaleY = 0.7+0.3*t, 1.3-0.3*t
		l.Opacity = min(1, 2*t)
		return l
	}
}

const spring = "Spring"

var curves = []struct {
	name string
	ease motion.Easing
}{
	{"Linear", motion.Linear}, {"Ease in", motion.EaseIn}, {"Ease out", motion.EaseOut}, {"Ease in-out", motion.EaseInOut},
	{"Cubic out", motion.CubicOut}, {"Quint out", motion.QuintOut}, {"Expo out", motion.ExpoOut}, {"Circ in-out", motion.CircInOut},
	{"Back out", motion.BackOut}, {"Elastic out", motion.ElasticOut}, {"Bounce out", motion.BounceOut}, {"Steps", motion.Steps(6)},
}

var curveNames = func() []string {
	names := []string{spring}
	for _, c := range curves {
		names = append(names, c.name)
	}
	return names
}()

type card struct {
	key   string
	color int
}

// Model is the state of the demo.
type Model struct {
	Page    string
	Shown   bool
	Loop    bool
	Picked  []bool // of the catalogue
	Curve   string
	Out     bool // the exit takes the same time as the entrance
	Off     bool
	Dialog  bool
	Cards   []card
	next    int
	Opened  string // key of the card shown alone
	Knob    bool
	knob    motion.Value
	changed bool // of the motion of the Renderer

	Duration, Bounce, Delay, Slow float64
	Distance, Start, Blur         float64
	flip                          time.Time // of the loop, on the clock of the animations
}

// NewModel returns the state at the start.
func NewModel() *Model {
	m := &Model{Page: "effects", Shown: true, Picked: make([]bool, len(catalogue)), Curve: spring, Duration: 400, Bounce: 0.15, Slow: 1, Distance: 60, Start: 0.8, Blur: 12}
	m.Picked[0], m.Picked[1] = true, true
	for range 6 {
		m.add()
	}
	return m
}

func (m *Model) add() {
	m.next++
	at := 0
	if len(m.Cards) > 0 {
		at = rand.IntN(len(m.Cards) + 1)
	}
	m.Cards = append(m.Cards[:at], append([]card{{key: "card-" + string(rune('A'+(m.next-1)%26)) + string(rune('0'+(m.next-1)/26%10)), color: m.next % len(colors)}}, m.Cards[at:]...)...)
}

func (m *Model) shuffle() {
	rand.Shuffle(len(m.Cards), func(i, j int) { m.Cards[i], m.Cards[j] = m.Cards[j], m.Cards[i] })
}

// timing is what the sliders say.
func (m *Model) timing() motion.Timing {
	d := time.Duration(m.Duration) * time.Millisecond
	t := motion.Spring(d, m.Bounce)
	for _, c := range curves {
		if c.name == m.Curve {
			t = motion.Tween(d, c.ease)
		}
	}
	return t.After(time.Duration(m.Delay) * time.Millisecond)
}

// effect combines those that are picked.
func (m *Model) effect() motion.Effect {
	var all []motion.Effect
	for i, on := range m.Picked {
		if on {
			all = append(all, catalogue[i].make(m))
		}
	}
	return motion.Combine(all...)
}

func (m *Model) transition() motion.Transition { return motion.Both(m.effect(), m.timing()) }

// motion is that of the Renderer.
func (m *Model) motion() gui.Motion {
	pop := motion.Transition{
		In:  motion.Phase{Effect: motion.Combine(motion.Fade(), motion.From(0.5, 0, motion.Scale(0.95))), Timing: motion.Spring(250*time.Millisecond, 0.1)},
		Out: motion.Phase{Effect: motion.Fade(), Timing: motion.Tween(120*time.Millisecond, motion.EaseOut)},
	}
	return gui.Motion{Off: m.Off, Slow: m.Slow, Menu: pop, Tooltip: pop, Dialog: m.transition()}
}
