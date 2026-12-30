package ui

import (
	"testing"
	"time"

	"bnema.dev/libnefer/gui/internal/css"
	"bnema.dev/libnefer/gui/internal/layout"
	"github.com/stretchr/testify/require"
)

const hovers = `
pressable { background: rgb(0,0,0); color: rgb(0,0,0); transition: background-color 100ms linear, color 100ms linear; }
pressable:hover { background: rgb(100%,0,0); color: rgb(100%,0,0); }
pressable.fixed text { color: blue; }
`

func (s *stage) command(op string) layout.Command {
	s.t.Helper()
	for _, c := range s.r.output.Display {
		if c.Op == op {
			return c
		}
	}
	s.t.Fatal("no " + op)
	return layout.Command{}
}

func hoverable(root Node) {
	n, _ := root.Pressable(Key("p"))
	n.Rect(0, 0, 60, 20)
	n.Text("hello")
}

func TestCSSTransition(t *testing.T) {
	onStage(t, ``, func(s *stage) {
		s.r.styles = css.Compile(css.UA(), css.Parse(`text{display:block;width:60px;height:20px}`+hovers+`pressable:hover{background:#ff0000;color:#ff0000}`))
		s.show(hoverable)
		require.Zero(t, s.command("rect").Color.R)
		s.r.route(platformInput{Kind: "motion", X: 5, Y: 5})
		require.True(t, s.frame())
		require.InDelta(t, 0, s.command("rect").Color.R, 1e-6)
		s.after(50 * time.Millisecond)
		require.InDelta(t, 0.5, s.command("rect").Color.R, 1e-6)
		s.r.route(platformInput{Kind: "motion", X: 5, Y: 100})
		s.after(0)
		require.InDelta(t, 0.5, s.command("rect").Color.R, 1e-6, "no jump on the way back")
		s.after(50 * time.Millisecond)
		require.InDelta(t, 0.25, s.command("rect").Color.R, 1e-6)
		s.rest()
		require.Zero(t, s.command("rect").Color.R)
		require.False(t, s.after(time.Second))
	})
}

func TestInheritedColorFollows(t *testing.T) {
	onStage(t, ``, func(s *stage) {
		view := func(class string) func(Node) {
			return func(root Node) {
				box := root.Box(Key("a"), Class(class))
				box.Rect(0, 0, 60, 20)
				box.Box(Key("b")).Text("hello")
			}
		}
		s.r.styles = css.Compile(css.UA(), css.Parse(`text{display:block;width:60px;height:20px} .off{color:#000000;transition:color 100ms linear} .on{color:#ff0000;transition:color 100ms linear}`))
		s.show(view("off"))
		s.show(view("on"))
		s.after(50 * time.Millisecond)
		require.InDelta(t, 0.5, s.command("text").Color.R, 1e-6)
		s.rest()
		require.InDelta(t, 1, s.command("text").Color.R, 1e-6)
		s.show(nothing)
		require.Empty(t, s.r.motion.styles)
	})
}

func TestCSSTransitionOff(t *testing.T) {
	onStage(t, `.on{background:red;transition:all 1s} .off{background:blue;transition:all 1s}`, func(s *stage) {
		s.r.motion.config.Off = true
		box := func(class string) func(Node) {
			return func(root Node) { root.Box(Key("a"), Class(class)).Rect(0, 0, 5, 5) }
		}
		s.show(box("off"))
		s.show(box("on"))
		require.Equal(t, 1.0, s.command("rect").Color.R)
		require.False(t, s.after(time.Second))
	})
}

func TestOwnColorIsNotInherited(t *testing.T) {
	onStage(t, ``, func(s *stage) {
		s.r.styles = css.Compile(css.UA(), css.Parse(`text,slider{display:block;width:60px;height:20px} column{transition:all 100ms linear;color:#000000;accent-color:#000000} column.on{color:#ff0000;accent-color:#ff0000} text.own{color:#ff0000}`))
		value := 50.0
		view := func(class string) func(Node) {
			return func(root Node) {
				col := root.Column(Key("a"), Class(class))
				col.Rect(0, 0, 100, 100)
				col.Text("hello", Class("own"))
				col.Slider("", &value, 0, 100, 1)
			}
		}
		s.show(view("off"))
		s.show(view("on"))
		s.after(50 * time.Millisecond)
		require.InDelta(t, 1, s.command("text").Color.R, 1e-6)
		accent := false
		for _, c := range s.r.output.Display {
			accent = accent || c.Op == "rect" && c.Color.R > 0.49 && c.Color.R < 0.51
		}
		require.True(t, accent, "the slider follows")
	})
}
