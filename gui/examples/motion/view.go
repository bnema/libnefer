package main

import (
	"math"
	"strconv"
	"time"

	"bnema.dev/libnefer/gui"
	"bnema.dev/libnefer/gui/motion"
)

var (
	pages  = []struct{ key, name string }{{"effects", "Effects"}, {"list", "List"}, {"shared", "Shared element"}, {"values", "Values and CSS"}}
	colors = []string{"red", "orange", "green", "teal", "blue", "purple"}

	quick  = motion.Spring(300*time.Millisecond, 0)
	turn   = motion.Transition{In: motion.Phase{Effect: motion.Combine(motion.Fade(), motion.Fly(0, 12)), Timing: quick}}
	stageW = 660.0 // set by the size of the window
	stageH = 600.0
)

func view(f *gui.Frame, m *Model) {
	root := f.Root()
	w, h := f.Size()
	stageW, stageH = max(200, w-240-280-3*16), max(200, h-56-3*16)
	bar := root.Row(gui.Class("top"))
	bar.Text("Motion", gui.Class("logo"))
	tabs(bar, m)
	body := root.Row(gui.Class("body"))
	left := body.Column(gui.Class("panel"), gui.Class("left"))
	left.Text("Effects", gui.Class("title"))
	for i, e := range catalogue {
		if left.Checkbox(e.name, &m.Picked[i]).Changed() {
			m.changed = true
		}
	}
	left.Text("They combine: pick several.", gui.Class("hint"))

	stage := body.Stack(gui.Key("stage"), gui.Class("stage"))
	page := stage.Stack(gui.Key("page-"+m.Page), gui.Class("page"), gui.Transition(turn))
	page.Rect(0, 0, stageW, stageH)
	switch m.Page {
	case "effects":
		effects(f, page, m)
	case "list":
		list(page, m)
	case "shared":
		shared(page, m)
	case "values":
		values(f, page, m)
	}
	settings(f, body, m)
	if d, ok := f.Dialog(&m.Dialog, gui.Class("card")); ok {
		d.Text("A dialog", gui.Class("title"))
		d.Text("It comes and goes with the effects that are picked.")
		if d.Button("Close").Activated() {
			m.Dialog = false
		}
	}
}

// tabs shows the pages. The pill behind the current one goes from tab to tab.
func tabs(bar gui.Node, m *Model) {
	const width = 132
	row := bar.Stack(gui.Class("tabs"))
	for i, p := range pages {
		if m.Page == p.key {
			row.Box(gui.Key("pill"), gui.Class("pill"), gui.Glide(motion.Spring(350*time.Millisecond, 0.1))).Rect(float64(i)*width, 0, width, 32)
		}
	}
	for i, p := range pages {
		class := "tab"
		if m.Page == p.key {
			class = "tab-current"
		}
		n, ev := row.Pressable(gui.Key(p.key), gui.Class("tab"), gui.Class(class), gui.Focusable(true))
		n.Rect(float64(i)*width, 0, width, 32)
		n.Text(p.name)
		if ev.Activated() {
			m.Page = p.key
		}
	}
}

func effects(f *gui.Frame, page gui.Node, m *Model) {
	pause := time.Duration(m.Duration+m.Delay)*time.Millisecond*2 + 500*time.Millisecond
	if m.Loop {
		if now := f.Clock(); m.flip.IsZero() || now.Sub(m.flip) > pause {
			m.Shown, m.flip = !m.Shown, now
		}
		// A value on its way keeps the frames coming.
		m.knobLoop(f, pause)
	}
	w, h := 300.0, 200.0
	if m.Shown {
		c := page.Column(gui.Key("sample"), gui.Class("card"), gui.Class("sample"), gui.Transition(m.transition()))
		c.Rect((stageW-w)/2, (stageH-h)/2-30, w, h)
		c.Text("Hello", gui.Class("big"))
		c.Text("The whole card is one picture: what overlaps does not show through.")
		row := c.Row(gui.Class("swatches"))
		for _, color := range colors {
			row.Box(gui.Class("swatch"), gui.Class(color))
		}
	}
	bar := page.Row(gui.Key("bar"), gui.Class("actions"))
	bar.Rect(0, stageH-60, stageW, 40)
	name := "Show"
	if m.Shown {
		name = "Hide"
	}
	if bar.Button(name, gui.Key("toggle"), gui.Class("primary")).Activated() {
		m.Shown = !m.Shown
	}
	if bar.Button("Dialog", gui.Key("dialog")).Activated() {
		m.Dialog = true
	}
	bar.Checkbox("Loop", &m.Loop)
}

func (m *Model) knobLoop(f *gui.Frame, pause time.Duration) {
	target := 0.0
	if m.Shown {
		target = 1
	}
	f.Animate(&m.knob, target, motion.Tween(pause+50*time.Millisecond, motion.Linear))
}

func list(page gui.Node, m *Model) {
	const size, gap = 104.0, 12.0
	columns := max(1, int((stageW-2*gap)/(size+gap)))
	left := (stageW - float64(columns)*(size+gap) + gap) / 2
	for i, c := range m.Cards {
		n, ev := page.Pressable(gui.Key(c.key), gui.Class("tile"), gui.Class(colors[c.color]), gui.Glide(m.timing()), gui.Transition(m.transition()))
		n.Rect(left+float64(i%columns)*(size+gap), 24+float64(i/columns)*(size+gap), size, size)
		n.Text(c.key[5:])
		if ev.Activated() {
			m.Cards = append(append([]card(nil), m.Cards[:i]...), m.Cards[i+1:]...)
			break
		}
	}
	bar := page.Row(gui.Key("bar"), gui.Class("actions"))
	bar.Rect(0, stageH-60, stageW, 40)
	if bar.Button("Add", gui.Class("primary")).Activated() && len(m.Cards) < columns*4 {
		m.add()
	}
	if bar.Button("Shuffle").Activated() {
		m.shuffle()
	}
	bar.Text("Click a tile to remove it.", gui.Class("hint"))
}

func shared(page gui.Node, m *Model) {
	const size, gap = 120.0, 16.0
	if m.Opened == "" {
		left := (stageW - 3*size - 2*gap) / 2
		for i, color := range colors {
			n, ev := page.Pressable(gui.Key(color), gui.Class("tile"), gui.Class(color), gui.Shared(color, m.timing()))
			n.Rect(left+float64(i%3)*(size+gap), 80+float64(i/3)*(size+gap), size, size)
			if ev.Activated() {
				m.Opened = color
			}
		}
	} else {
		n, ev := page.Pressable(gui.Key("opened-"+m.Opened), gui.Class("tile"), gui.Class("opened"), gui.Class(m.Opened), gui.Shared(m.Opened, m.timing()))
		n.Rect(40, 40, stageW-80, stageH-140)
		n.Text("Click to close")
		if ev.Activated() {
			m.Opened = ""
		}
	}
	page.Box(gui.Key("hint")).Rect(0, stageH-48, stageW, 24).Text("Click a tile: the large one takes over from its place.", gui.Class("hint"), gui.Class("center"))
}

func values(f *gui.Frame, page gui.Node, m *Model) {
	target := 0.0
	if m.Knob {
		target = 1
	}
	at := f.Animate(&m.knob, target, m.timing())
	track := page.Stack(gui.Key("track"), gui.Class("track"))
	track.Rect(40, 60, stageW-80, 60)
	track.Box(gui.Class("ball")).Rect(10+at*(stageW-80-60), 10, 40, 40)
	number := page.Box(gui.Key("number"))
	number.Rect(40, 130, 200, 24)
	number.Text("Frame.Animate: " + strconv.FormatFloat(at, 'f', 3, 64))
	bar := page.Row(gui.Key("bar"), gui.Class("actions"))
	bar.Rect(0, 160, stageW, 40)
	if bar.Button("Move", gui.Class("primary")).Activated() {
		m.Knob = !m.Knob
	}
	row := page.Row(gui.Key("css"), gui.Class("actions"))
	row.Rect(0, 260, stageW, 120)
	for _, name := range []string{"color", "shadow", "radius"} {
		n, _ := row.Pressable(gui.Key(name), gui.Class("hover"), gui.Class("hover-"+name))
		n.Text(name)
	}
	page.Box(gui.Key("hint")).Rect(0, 390, stageW, 24).Text("Rest the pointer on them: CSS transitions.", gui.Class("hint"), gui.Class("center"))
}

func settings(f *gui.Frame, body gui.Node, m *Model) {
	p := body.Column(gui.Class("panel"), gui.Class("right"))
	p.Text("Timing", gui.Class("title"))
	changed := p.Select("Curve", curveNames, &m.Curve).Changed()
	plot(p, m)
	slider := func(label, unit string, v *float64, lo, hi, step float64) {
		row := p.Row(gui.Key("name-"+label), gui.Class("name"))
		row.Text(label)
		row.Spacer(gui.Class("grow"))
		row.Text(strconv.FormatFloat(*v, 'f', -1, 64)+unit, gui.Class("hint"))
		old := *v
		p.Slider("", v, lo, hi, step, gui.Key("slider-"+label))
		*v = math.Round(*v*100) / 100 // the steps of the slider are not exact
		changed = changed || *v != old
	}
	slider("Duration", " ms", &m.Duration, 50, 2000, 10)
	if m.Curve == spring {
		slider("Bounce", "", &m.Bounce, -0.8, 0.9, 0.05)
	}
	slider("Delay", " ms", &m.Delay, 0, 1000, 10)
	p.Text("Effects", gui.Class("title"))
	slider("Distance", " px", &m.Distance, 0, 300, 5)
	slider("Start size", "", &m.Start, 0, 1.5, 0.05)
	slider("Blur", " px", &m.Blur, 0, 40, 1)
	p.Text("Look closer", gui.Class("title"))
	slider("Slow motion", "×", &m.Slow, 1, 20, 1)
	if p.Checkbox("Reduced motion", &m.Off).Changed() {
		changed = true
	}
	m.changed = m.changed || changed
}

// plot draws how far a value is over time, which is what the sliders change.
func plot(p gui.Node, m *Model) {
	const w, h, dots = 232.0, 110.0, 116
	box := p.Stack(gui.Key("plot"), gui.Class("plot"))
	box.Box(gui.Class("rule")).Rect(0, 25, w, 1)
	box.Box(gui.Class("rule")).Rect(0, 85, w, 1)
	var v motion.Value
	start := time.Unix(0, 0)
	t := m.timing()
	total := t.Delay + t.Duration
	if t.Springy {
		total += t.Duration / 2
	}
	v.To(1, t, start)
	for i := range dots {
		x := v.At(start.Add(total * time.Duration(i) / dots))
		box.Box(gui.Class("dot")).Rect(float64(i)*w/dots, 85-60*x-1.5, 3, 3)
	}
}
