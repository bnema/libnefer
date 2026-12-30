package ui

import (
	"slices"
	"strconv"
	"testing"
	"testing/synctest"
	"time"

	"bnema.dev/libnefer/gui/internal/css"
	"bnema.dev/libnefer/gui/internal/layout"
	"bnema.dev/libnefer/gui/motion"
	"github.com/stretchr/testify/require"
)

const long = 100 * time.Millisecond

var even = motion.Tween(long, motion.Linear)

// stage builds a view that tests change, on a clock that they advance.
type stage struct {
	t     *testing.T
	r     *runtime
	view  func(root Node)
	built int
}

func onStage(t *testing.T, css string, test func(s *stage)) {
	synctest.Test(t, func(t *testing.T) {
		s := &stage{t: t, r: layerRuntime(css)}
		s.r.width, s.r.height = 400, 300
		test(s)
	})
}

// show changes the view and draws a frame.
func (s *stage) show(view func(root Node)) {
	s.t.Helper()
	s.view = view
	s.r.Redraw()
	require.True(s.t, s.frame())
}

func (s *stage) frame() bool {
	return s.r.Build(func(f *Frame) {
		s.built++
		s.view(f.Root().Stack(Key("stack")))
	})
}

// after draws a frame a moment later, and reports whether there was one to draw.
func (s *stage) after(d time.Duration) bool {
	time.Sleep(d)
	return s.frame()
}

// rest waits until nothing moves.
func (s *stage) rest() {
	s.t.Helper()
	for range 500 {
		if !s.after(16 * time.Millisecond) {
			return
		}
	}
	s.t.Fatal("it never stops")
}

// groups are the looks in the display list that are not the natural one.
func (s *stage) groups() (all []layout.Group) {
	s.t.Helper()
	depth := 0
	for _, c := range s.r.output.Display {
		switch c.Op {
		case "group-push":
			depth++
			if c.Group.Look != motion.Still {
				all = append(all, *c.Group)
			}
		case "group-pop":
			depth--
		}
		require.GreaterOrEqual(s.t, depth, 0)
	}
	require.Zero(s.t, depth, "groups are balanced")
	return all
}

func (s *stage) only() layout.Group {
	s.t.Helper()
	all := s.groups()
	require.Len(s.t, all, 1)
	return all[0]
}

func nothing(Node) {}

func fadeBox(key string, x float64) func(Node) {
	return func(root Node) {
		root.Box(Key(key), Class("a"), Transition(motion.Both(motion.Fade(), even))).Rect(x, 0, 50, 20)
	}
}

const painted = `.a{background:red} .b{background:blue}`

func TestTransitionInAndOut(t *testing.T) {
	onStage(t, painted, func(s *stage) {
		s.show(nothing)
		s.show(fadeBox("a", 0))
		require.Zero(t, s.only().Look.Opacity)
		require.True(t, s.after(25*time.Millisecond))
		require.InDelta(t, 0.25, s.only().Look.Opacity, 1e-6)
		s.rest()
		require.Empty(t, s.groups(), "at rest it costs nothing")

		s.show(nothing)
		require.True(t, s.after(25*time.Millisecond))
		g := s.only()
		require.InDelta(t, 0.75, g.Look.Opacity, 1e-6)
		require.Equal(t, layout.Rect{W: 50, H: 20}, g.Box)
		s.rest()
		require.Empty(t, s.r.motion.ghosts)
		require.Empty(t, s.r.motion.all)
		require.False(t, slices.ContainsFunc(s.r.output.Display, func(c layout.Command) bool { return c.Op == "rect" }))
	})
}

// What is gone takes no input.
func TestGoneTakesNoInput(t *testing.T) {
	onStage(t, painted, func(s *stage) {
		s.show(fadeBox("a", 0))
		at := layout.Hit(s.r.output.Tree, 10, 10)
		s.show(nothing)
		require.Len(t, s.r.motion.ghosts, 1)
		require.NotEqual(t, at, layout.Hit(s.r.output.Tree, 10, 10))
	})
}

func TestNothingPlaysInTheFirstFrame(t *testing.T) {
	onStage(t, painted, func(s *stage) {
		s.show(fadeBox("a", 0))
		require.Empty(t, s.groups())
		require.False(t, s.after(time.Second), "and nothing is drawn at rest")
	})
}

// The frames of an animation do not call the view, except the one that forgets what
// is gone.
func TestAnimationWithoutView(t *testing.T) {
	onStage(t, painted, func(s *stage) {
		s.show(nothing)
		s.show(fadeBox("a", 0))
		built := s.built
		frames := 0
		for s.after(10 * time.Millisecond) {
			frames++
		}
		require.Equal(t, built, s.built)
		require.InDelta(t, 10, frames, 1)
		s.show(nothing)
		built = s.built
		s.rest()
		require.Equal(t, built+1, s.built)
	})
}

func TestTurnsAroundOnTheWay(t *testing.T) {
	onStage(t, painted, func(s *stage) {
		s.show(fadeBox("a", 0))
		s.show(nothing)
		s.after(40 * time.Millisecond)
		gone := s.only().Look.Opacity
		require.InDelta(t, 0.6, gone, 1e-6)
		s.show(fadeBox("a", 0))
		require.InDelta(t, gone, s.only().Look.Opacity, 1e-6, "no jump")
		require.Empty(t, s.r.motion.ghosts)
		s.rest()
		require.Empty(t, s.groups())
		s.show(nothing)
		s.after(10 * time.Millisecond)
		s.show(fadeBox("a", 0))
		s.after(10 * time.Millisecond)
		s.show(nothing)
		s.after(10 * time.Millisecond)
		require.Len(t, s.groups(), 1)
		s.rest()
		require.Empty(t, s.r.motion.ghosts)
	})
}

// The exit may have another effect than the entrance that it interrupts.
func TestOtherEffectStartsAtTheSameLook(t *testing.T) {
	onStage(t, painted, func(s *stage) {
		way := motion.Transition{In: motion.Phase{Effect: motion.Fly(100, 0), Timing: even}, Out: motion.Phase{Effect: motion.Combine(motion.Fade(), motion.Scale(0.5)), Timing: even}}
		s.show(nothing)
		s.show(func(root Node) {
			root.Box(Key("a"), Class("a"), Transition(way)).Rect(0, 0, 50, 20)
		})
		s.after(50 * time.Millisecond)
		before := s.only().Look
		require.InDelta(t, 50, before.X, 1e-6)
		s.show(nothing)
		after := s.only().Look
		require.InDelta(t, before.X, after.X, 1e-6)
		require.InDelta(t, before.ScaleX, after.ScaleX, 1e-6)
		require.InDelta(t, before.Opacity, after.Opacity, 1e-6)
		s.rest()
		require.Empty(t, s.r.motion.ghosts)
	})
}

func TestTransitionIsLocal(t *testing.T) {
	onStage(t, painted, func(s *stage) {
		inside := func(root Node) { fadeBox("a", 0)(root.Stack(Key("holder"))) }
		s.show(nothing)
		s.show(inside)
		require.Empty(t, s.groups(), "it came with its parent")
		s.show(nothing)
		require.Empty(t, s.r.motion.ghosts, "and went with it")
	})
}

func TestLeaving(t *testing.T) {
	onStage(t, painted, func(s *stage) {
		page := func(key string, by float64) func(Node) {
			return func(root Node) {
				holder := root.Stack(Key("pages"), Leaving(motion.Phase{Effect: motion.Fly(by, 0), Timing: even}))
				holder.Rect(0, 0, 200, 100)
				holder.Box(Key(key), Class("a"), Transition(motion.Both(motion.Fade(), even))).Rect(0, 0, 50, 20)
			}
		}
		s.show(page("a", 10))
		s.show(page("b", 100))
		s.after(50 * time.Millisecond)
		all := s.groups()
		require.Len(t, all, 2)
		require.InDelta(t, 50, all[0].Look.X+all[1].Look.X, 1e-6, "as the parent says now")
		s.rest()
		require.Empty(t, s.r.motion.ghosts)
	})
}

func TestGlide(t *testing.T) {
	onStage(t, painted, func(s *stage) {
		at := func(x, y float64) func(Node) {
			return func(root Node) { root.Box(Key("a"), Class("a"), Glide(even)).Rect(x, y, 50, 20) }
		}
		s.show(at(0, 0))
		s.show(at(100, 40))
		require.Equal(t, layout.Rect{X: 100, Y: 40, W: 50, H: 20}, s.only().Box, "the layout is there at once")
		require.InDelta(t, -100, s.only().Look.X, 1e-6)
		s.after(50 * time.Millisecond)
		require.InDelta(t, -50, s.only().Look.X, 1e-6)
		require.InDelta(t, -20, s.only().Look.Y, 1e-6)
		s.show(at(0, 0)) // back, from where it is
		require.InDelta(t, 50, s.only().Look.X, 1e-6)
		s.rest()
		require.Empty(t, s.groups())
	})
}

func TestMorph(t *testing.T) {
	onStage(t, painted, func(s *stage) {
		at := func(x, w float64) func(Node) {
			return func(root Node) { root.Box(Key("a"), Class("a"), Morph(even)).Rect(x, 0, w, 20) }
		}
		s.show(at(0, 50))
		s.show(at(100, 200))
		l := s.only().Look
		require.InDelta(t, 0.25, l.ScaleX, 1e-6)
		require.InDelta(t, -100, l.X, 1e-6)
		require.Zero(t, l.OriginX)
		s.rest()
		require.Empty(t, s.groups())
	})
}

// Neither a scroll nor a move of the parent is a move of the element, and a window
// that is resized is followed at once.
func TestGlideOnlyInTheParent(t *testing.T) {
	onStage(t, painted, func(s *stage) {
		in := func(x float64) func(Node) {
			return func(root Node) {
				root.Stack(Key("holder")).Rect(x, 0, 200, 200).Box(Key("a"), Class("a"), Glide(even)).Rect(10, 0, 50, 20)
			}
		}
		s.show(in(0))
		s.show(in(100))
		require.Empty(t, s.groups())
		wide := func(root Node) { root.Box(Key("a"), Class("a"), Glide(even)).Rect(root.frame.width-50, 0, 50, 20) }
		s.show(wide)
		s.r.route(platformInput{Kind: "resize", Width: 300, Height: 300, Scale: 1})
		s.show(wide)
		require.Empty(t, s.groups())
	})
}

func shared(key string, x, w float64) func(Node) {
	return func(root Node) {
		root.Box(Key(key), Class(key), Shared("one", even)).Rect(x, 0, w, 20)
	}
}

func TestShared(t *testing.T) {
	onStage(t, painted, func(s *stage) {
		s.show(shared("a", 0, 50))
		s.show(shared("b", 100, 100))
		all := s.groups()
		require.Len(t, all, 1, "the old picture is where it was")
		require.Equal(t, 100.0, all[0].Box.X)
		require.InDelta(t, -100, all[0].Look.X, 1e-6)
		require.InDelta(t, 0.5, all[0].Look.ScaleX, 1e-6)
		require.Zero(t, all[0].Look.Opacity)
		s.after(50 * time.Millisecond)
		all = s.groups()
		require.Len(t, all, 2)
		require.Zero(t, all[0].Box.X, "the old one is under the new one")
		require.InDelta(t, 50, all[0].Look.X, 1e-6)
		require.InDelta(t, 1.5, all[0].Look.ScaleX, 1e-6, "and takes the same shape")
		require.InDelta(t, 1, all[0].Look.Opacity, 1e-6)
		require.InDelta(t, 0.5, all[1].Look.Opacity, 1e-6)

		s.show(shared("a", 0, 50)) // back on the way
		all = s.groups()
		require.Len(t, all, 2)
		require.InDelta(t, 50, all[1].Look.X, 1e-6)
		require.InDelta(t, 0.5, all[1].Look.Opacity, 1e-6)
		s.rest()
		require.Empty(t, s.groups())
		require.Empty(t, s.r.motion.ghosts)
	})
}

// What travels is over its siblings, with the picture it takes over from.
func TestSharedIsOnTop(t *testing.T) {
	onStage(t, painted+`.c{background:lime}`, func(s *stage) {
		view := func(first string, x float64) func(Node) {
			return func(root Node) {
				shared(first, x, 50)(root)
				root.Box(Key("sibling"), Class("c")).Rect(20, 0, 50, 20)
			}
		}
		s.show(view("a", 0))
		s.show(view("b", 100))
		s.after(50 * time.Millisecond)
		var order string
		for _, c := range s.r.output.Display {
			if c.Op == "rect" {
				order += map[css.Color]string{{R: 1, A: 1}: "a", {B: 1, A: 1}: "b", {G: 1, A: 1}: "c"}[c.Color]
			}
		}
		require.Equal(t, "cab", order)
		s.groups()
		s.after(48 * time.Millisecond)
		require.Less(t, s.groups()[0].Look.Opacity, 0.1, "the old one is not cut off at the end")
		s.rest()
		require.Empty(t, s.groups())
	})
}

func TestSharedChain(t *testing.T) {
	onStage(t, painted, func(s *stage) {
		s.show(shared("a", 0, 50))
		for i, key := range []string{"b", "c", "d", "a", "b"} {
			s.show(shared(key, float64(50*i), 50))
			s.after(10 * time.Millisecond)
			require.LessOrEqual(t, len(s.r.motion.ghosts), 1)
		}
		s.rest()
		require.Empty(t, s.groups())
	})
}

// A picture that is gone stays between its neighbors.
func TestGoneKeepsItsPlaceInTheOrder(t *testing.T) {
	onStage(t, painted, func(s *stage) {
		view := func(middle bool) func(Node) {
			return func(root Node) {
				root.Box(Key("under"), Class("b")).Rect(0, 0, 50, 20)
				if middle {
					fadeBox("a", 0)(root)
				}
				root.Box(Key("over"), Class("b")).Rect(0, 0, 50, 20)
			}
		}
		s.show(view(true))
		s.show(view(false))
		s.after(10 * time.Millisecond)
		var order []string
		for _, c := range s.r.output.Display {
			if c.Op == "rect" {
				if c.Color.R > 0 {
					order = append(order, "gone")
				} else {
					order = append(order, "there")
				}
			}
		}
		require.Equal(t, []string{"there", "gone", "there"}, order)
	})
}

// What is gone keeps its picture, even of a grid that the application changes.
func TestGoneKeepsItsPicture(t *testing.T) {
	r := newRendererForMotion(t)
	synctest.Test(t, func(t *testing.T) {
		s := &stage{t: t, r: r}
		grid := &CellGrid{Cols: 1, Rows: 1, Cells: []Cell{{Rune: 'x'}}}
		s.show(func(root Node) {
			box := root.Column(Key("a"), Class("a"), Transition(motion.Both(motion.Fade(), even)))
			box.Rect(0, 0, 50, 50)
			box.Text("hello")
			box.Cells(grid, Inline("height:20px"))
		})
		s.show(nothing)
		grid.Cells[0].Rune = 'y'
		s.show(func(root Node) { root.Text("another text, longer than the one before") })
		found := 0
		for _, c := range s.r.output.Display {
			if c.Cells != nil {
				require.Equal(t, 'x', c.Cells.Grid.Cells[0].Rune)
				found++
			}
			if c.Text == "hello" {
				require.Len(t, c.Runs[0].Glyphs, 5)
				found++
			}
		}
		require.Equal(t, 2, found)
	})
}

func newRendererForMotion(t *testing.T) *runtime {
	r, _ := newTestRenderer(t)
	r.rt.width, r.rt.height = 400, 300
	return r.rt
}

func TestLook(t *testing.T) {
	onStage(t, painted, func(s *stage) {
		l := motion.Still
		l.Opacity, l.Blur = 0.5, 4
		s.show(func(root Node) { root.Box(Key("a"), Class("a"), Look(l)).Rect(0, 0, 50, 20) })
		require.Equal(t, l, s.only().Look)
		require.False(t, s.after(time.Second))
	})
}

func TestAnimate(t *testing.T) {
	onStage(t, painted, func(s *stage) {
		var v motion.Value
		target, seen := 0.0, 0.0
		view := func(root Node) { seen = root.frame.Animate(&v, target, even) }
		s.show(view)
		require.False(t, s.after(time.Second))
		target = 100
		s.show(view)
		require.Zero(t, seen)
		require.True(t, s.after(30*time.Millisecond))
		require.InDelta(t, 30, seen, 1e-6)
		s.rest()
		require.Equal(t, 100.0, seen)
	})
}

func TestSlowAndOff(t *testing.T) {
	onStage(t, painted, func(s *stage) {
		s.r.motion.config.Slow = 10
		s.show(nothing)
		s.show(fadeBox("a", 0))
		s.after(50 * time.Millisecond)
		require.InDelta(t, 0.05, s.only().Look.Opacity, 1e-6)
		s.r.motion.config = Motion{Off: true}
		s.show(fadeBox("a", 0))
		require.Empty(t, s.groups(), "what moves ends")
		require.False(t, s.after(time.Second))
		s.show(nothing)
		require.Empty(t, s.r.motion.ghosts)
		require.False(t, s.after(time.Second))
	})
}

// A frame that comes late does not skip the movement.
func TestSlowFrame(t *testing.T) {
	onStage(t, painted, func(s *stage) {
		s.show(nothing)
		s.show(fadeBox("a", 0))
		s.after(5 * time.Second)
		require.InDelta(t, 0.5, s.only().Look.Opacity, 1e-6)
	})
}

func TestMenusAndDialogs(t *testing.T) {
	onStage(t, `backdrop,dialog,tooltip{background:red}`, func(s *stage) {
		way := motion.Both(motion.Scale(0.9), even)
		s.r.motion.config = Motion{Dialog: way, Menu: way, Tooltip: way}
		open := false
		view := func(root Node) {
			if d, ok := root.frame.Dialog(&open); ok {
				d.Button("Close")
			}
		}
		s.show(view)
		open = true
		s.show(view)
		all := s.groups()
		require.Len(t, all, 2)
		require.Zero(t, all[0].Look.Opacity, "the backdrop fades")
		require.InDelta(t, 0.9, all[1].Look.ScaleX, 1e-6)
		s.rest()
		require.Empty(t, s.groups())
		open = false
		s.show(view)
		s.after(50 * time.Millisecond)
		all = s.groups()
		require.Len(t, all, 2)
		require.InDelta(t, 0.5, all[0].Look.Opacity, 1e-6)
		require.InDelta(t, 0.95, all[1].Look.ScaleX, 1e-6)
		open = true
		s.show(view)
		all = s.groups()
		require.InDelta(t, 0.5, all[0].Look.Opacity, 1e-6)
		require.InDelta(t, 0.95, all[1].Look.ScaleX, 1e-6, "both turn around")
		s.rest()
		require.Empty(t, s.r.motion.ghosts)
	})
}

func TestStepsDoNotAllocate(t *testing.T) {
	onStage(t, painted, func(s *stage) {
		s.show(nothing)
		s.r.motion.config.Slow = 1000
		s.show(fadeBox("a", 0))
		n := testing.AllocsPerRun(50, func() {
			time.Sleep(time.Millisecond)
			if !s.frame() {
				t.Fatal("no frame")
			}
		})
		require.LessOrEqual(t, n, 2.0) // of the test itself
	})
}

// Input that waited asks for a view, even when it changes nothing.
func TestHeldInputAsksForAView(t *testing.T) {
	onStage(t, painted, func(s *stage) {
		hold := false
		view := func(root Node) {
			root.Pressable(Key("p"), Class("a"))
			if hold {
				(&Renderer{rt: s.r}).HoldInput()
			}
		}
		s.show(view)
		s.r.route(platformInput{Kind: "motion", X: 5, Y: 5})
		s.rest()
		hold = true
		s.show(view)
		s.r.route(platformInput{Kind: "motion", X: 5, Y: 5})
		hold = false
		s.rest()
		at, waits := (&Renderer{rt: s.r}).Deadline()
		require.False(t, waits && !at.After(time.Now()), "the deadline stays elapsed")
		require.Empty(t, s.r.held)
	})
}

func TestPanicInAnEffect(t *testing.T) {
	onStage(t, painted, func(s *stage) {
		wrong := false
		effect := func(t float64, b motion.Box) motion.Look {
			if wrong {
				panic("effect")
			}
			return motion.Still
		}
		s.show(nothing)
		s.show(func(root Node) {
			root.Box(Key("a"), Class("a"), Transition(motion.Both(effect, even))).Rect(0, 0, 50, 20)
		})
		wrong = true
		time.Sleep(10 * time.Millisecond)
		require.Panics(t, func() { s.frame() })
		wrong = false
		require.True(t, s.r.mu.TryLock(), "unlocked")
		s.r.mu.Unlock()
		s.rest()
		require.Empty(t, s.groups(), "it goes on")
	})
}

func TestViewWithoutRoot(t *testing.T) {
	onStage(t, painted, func(s *stage) {
		s.show(fadeBox("a", 0))
		s.show(nothing)
		s.r.Redraw()
		s.r.Build(func(*Frame) {})
		time.Sleep(time.Second)
		require.False(t, s.r.Build(func(*Frame) {}))
	})
}

func TestSharedKeepTheirOrder(t *testing.T) {
	onStage(t, ``, func(s *stage) {
		view := func(set string, by float64) func(Node) {
			return func(root Node) {
				for i := range 6 {
					key := string(rune('0' + i))
					root.Box(Key(set+key), Inline("background:rgb("+key+"0,0,0)"), Shared(key, even)).Rect(by+float64(i), 0, 50, 20)
				}
			}
		}
		s.show(view("a", 0))
		s.show(view("b", 100))
		for range 8 {
			s.show(view("b", 100))
			last := -1.0
			for _, c := range s.r.output.Display {
				if c.Op == "rect" {
					require.GreaterOrEqual(t, c.Color.R, last)
					last = c.Color.R
				}
			}
		}
	})
}

// Work grows with the number of elements that go, not with its square.
func TestManyGo(t *testing.T) {
	onStage(t, painted, func(s *stage) {
		list := func(n int) func(Node) {
			return func(root Node) {
				for i := range n {
					fadeBox(strconv.Itoa(i), float64(i))(root)
				}
			}
		}
		s.show(list(600))
		s.show(list(300))
		require.Len(t, s.r.motion.ghosts, 300)
		for _, g := range s.r.motion.ghosts {
			require.Empty(t, g.before, "only those that are still there")
		}
		s.rest()
		require.Empty(t, s.r.motion.ghosts)
	})
}

func TestLosingAnOptionIsNotLeaving(t *testing.T) {
	onStage(t, painted, func(s *stage) {
		s.show(fadeBox("a", 0))
		s.show(func(root Node) { root.Box(Key("a"), Class("a")).Rect(0, 0, 50, 20) })
		require.Empty(t, s.r.motion.ghosts)
		s.show(shared("a", 0, 50))
		s.show(func(root Node) {
			root.Box(Key("a"), Class("a")).Rect(0, 0, 50, 20)
			shared("b", 100, 50)(root)
		})
		require.Empty(t, s.groups(), "it did not take over from one that stays")
	})
}

func TestGoneKeepsItsLook(t *testing.T) {
	onStage(t, painted, func(s *stage) {
		l := motion.Still
		l.Opacity, l.X = 0.3, 40
		s.show(func(root Node) {
			root.Box(Key("a"), Class("a"), Look(l), Transition(motion.Both(motion.Fade(), even))).Rect(0, 0, 50, 20)
		})
		s.show(nothing)
		require.InDelta(t, 0.3, s.only().Look.Opacity, 1e-6)
		require.InDelta(t, 40, s.only().Look.X, 1e-6)
	})
}

func TestOtherOriginDoesNotJump(t *testing.T) {
	onStage(t, painted, func(s *stage) {
		way := motion.Transition{In: motion.Phase{Effect: motion.From(0, 0, motion.Scale(0)), Timing: even}, Out: motion.Phase{Effect: motion.Fade(), Timing: even}}
		s.show(nothing)
		s.show(func(root Node) { root.Box(Key("a"), Class("a"), Transition(way)).Rect(0, 0, 200, 20) })
		s.after(50 * time.Millisecond)
		left := func() float64 { g := s.only(); return cornered(g.Look, g.Box).X }
		before := left()
		s.show(nothing)
		require.InDelta(t, before, left(), 1e-6)
		require.InDelta(t, 0.5, s.only().Look.ScaleX, 1e-6)
	})
}

func TestScrollIsNotAMove(t *testing.T) {
	onStage(t, painted, func(s *stage) {
		view := func(root Node) {
			list := root.Scroll(Key("list"))
			list.Rect(0, 0, 100, 100)
			for i := range 20 {
				list.Box(Key(strconv.Itoa(i)), Class("a"), Inline("height:20.3px"), Glide(even))
			}
		}
		s.show(view)
		s.r.route(platformInput{Kind: "axis", X: 10, Y: 10, Source: AxisSourceWheel, Value120Y: 240})
		for range 60 {
			s.after(5 * time.Millisecond)
			require.Empty(t, s.groups())
			require.False(t, s.r.motion.active)
		}
	})
}

func TestDialogWithItsOwnTransition(t *testing.T) {
	onStage(t, `backdrop,dialog{background:red}`, func(s *stage) {
		open := true
		view := func(root Node) {
			root.frame.Dialog(&open, Transition(motion.Both(motion.Scale(0.5), even)))
		}
		s.show(nothing)
		s.show(view)
		all := s.groups()
		require.Len(t, all, 2)
		require.InDelta(t, 0.5, all[1].Look.ScaleX, 1e-6)
	})
}

func TestMeasureHasTheSameClock(t *testing.T) {
	r, _ := newTestRenderer(t)
	r.rt.motion.config.Slow = 10
	r.rt.motion.clock = time.Unix(5000, 0)
	var seen time.Time
	_, _, err := r.Measure(&struct{}{}, func(f *Frame, _ *struct{}) { f.Root(); seen = f.Clock() }, 100)
	require.NoError(t, err)
	require.Equal(t, time.Unix(5000, 0), seen)
}

// A container only speaks for what is directly in it.
func TestLeavingAndLayers(t *testing.T) {
	onStage(t, `backdrop,dialog{background:red}`+painted, func(s *stage) {
		s.r.motion.config.Dialog = motion.Both(motion.Scale(0.5), even)
		open := true
		away := Leaving(motion.Phase{Effect: motion.Fly(100, 0), Timing: even})
		frame := func(child bool) {
			s.r.Redraw()
			require.True(t, s.r.Build(func(f *Frame) {
				f.Root(away)
				layer, _ := f.Layer(Key("layer"), away)
				if child {
					layer.Box(Key("a"), Class("a"), Transition(motion.Both(motion.Fade(), even))).Rect(0, 0, 50, 20)
				}
				f.Dialog(&open)
			}))
		}
		frame(true)
		open = false
		frame(false)
		s.view = nil
		time.Sleep(50 * time.Millisecond)
		require.True(t, s.r.Build(nil))
		var flown []float64
		for _, g := range s.groups() {
			flown = append(flown, g.Look.X)
		}
		slices.Sort(flown)
		require.Len(t, flown, 3)
		require.InDelta(t, 50, flown[2], 1e-6, "what is in the layer")
		require.InDelta(t, 0, flown[0], 1e-6)
		require.InDelta(t, 0, flown[1], 1e-6, "not the dialog")
	})
}

func TestSharedWithADialog(t *testing.T) {
	onStage(t, `backdrop,dialog{background:red} dialog{width:200px;height:100px;padding:0;border-width:0;min-width:0}`+painted, func(s *stage) {
		s.r.motion.config.Dialog = motion.Both(motion.Scale(0.5), even)
		open := false
		view := func(root Node) {
			if !open {
				shared("a", 0, 50)(root)
			}
			root.frame.Dialog(&open, Shared("one", even))
		}
		s.show(view)
		open = true
		s.show(view)
		s.rest()
		open = false
		s.show(view)
		s.after(50 * time.Millisecond)
		var card, fades int
		for _, g := range s.groups() {
			if g.Box.W == 50 && g.Look.ScaleX > 1 {
				card++
			}
			if g.Box.W == 200 {
				fades++
			}
		}
		require.Equal(t, 1, card, "the card comes from the place of the dialog")
		require.Equal(t, 1, fades, "which is drawn once")
		s.rest()
		require.Empty(t, s.r.motion.ghosts)
	})
}

func TestScalingLookDoesNotJump(t *testing.T) {
	onStage(t, painted, func(s *stage) {
		l := motion.Still
		l.ScaleX, l.ScaleY = 1.5, 1.5
		s.show(nothing)
		s.show(func(root Node) {
			root.Box(Key("a"), Class("a"), Look(l), Transition(motion.Transition{In: motion.Phase{Effect: motion.Scale(0.5), Timing: even}, Out: motion.Phase{Effect: motion.Fade(), Timing: even}})).Rect(0, 0, 200, 20)
		})
		s.after(50 * time.Millisecond)
		left := func() float64 { g := s.only(); return cornered(g.Look, g.Box).X }
		before := left()
		require.InDelta(t, -12.5, before, 1e-6)
		s.show(nothing)
		require.InDelta(t, before, left(), 1e-6)
	})
}

func TestNothingIsKeptAtRest(t *testing.T) {
	onStage(t, painted, func(s *stage) {
		for range 3 {
			s.show(shared("a", 0, 50))
			s.show(shared("b", 100, 50))
		}
		s.rest()
		s.show(shared("b", 100, 50))
		m := &s.r.motion
		for _, all := range [][]*mover{m.fresh[:cap(m.fresh)], m.missing[:cap(m.missing)], m.raised[:cap(m.raised)], m.ghosts[:cap(m.ghosts)]} {
			for _, v := range all {
				require.Nil(t, v)
			}
		}
	})
}

// A card and its picture both go on in a larger card: each is drawn once.
func TestSharedInShared(t *testing.T) {
	onStage(t, painted, func(s *stage) {
		card := func(key string, w float64) func(Node) {
			return func(root Node) {
				c := root.Stack(Key(key), Class("a"), Shared("card", even))
				c.Rect(0, 0, w, 100)
				c.Box(Key(key+"-picture"), Class("b"), Shared("picture", even)).Rect(10, 10, w/2, 20)
			}
		}
		s.show(card("small", 100))
		s.show(card("large", 300))
		s.after(50 * time.Millisecond)
		old := 0
		for _, c := range s.r.output.Display {
			if c.Op == "rect" && c.Color.B == 1 && c.Rect.W == 50 {
				old++
			}
		}
		require.Equal(t, 1, old)
		s.rest()
		require.Empty(t, s.r.motion.ghosts)
	})
}

// Those that go at different times each stay under what came after them.
func TestGoneAtDifferentTimes(t *testing.T) {
	onStage(t, painted+`.over{background:lime}`, func(s *stage) {
		view := func(a, b, over bool) func(Node) {
			return func(root Node) {
				if a {
					fadeBox("a", 0)(root)
				}
				if b {
					fadeBox("b", 0)(root)
				}
				root.Box(Key("unpainted")).Rect(0, 0, 50, 20)
				if over {
					root.Box(Key("over"), Class("over")).Rect(0, 0, 50, 20)
				}
			}
		}
		s.show(view(true, true, false))
		s.show(view(false, true, false))
		s.after(10 * time.Millisecond)
		s.show(view(false, true, true))
		s.show(view(false, false, true))
		require.Len(t, s.r.motion.ghosts, 2)
		order := ""
		for _, c := range s.r.output.Display {
			if c.Op == "rect" {
				order += map[bool]string{true: "o", false: "g"}[c.Color.G > 0]
			}
		}
		require.Contains(t, order, "go", "b is under what follows it")
	})
}
