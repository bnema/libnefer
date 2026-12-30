package render

import (
	"math"
	"testing"

	"bnema.dev/libnefer/gui/internal/css"
	"bnema.dev/libnefer/gui/internal/layout"
	"bnema.dev/libnefer/gui/internal/presentation/vkdevice"
	"bnema.dev/libnefer/gui/motion"
	"github.com/stretchr/testify/require"
)

func block(x, y, w, h float64) layout.Command {
	return layout.Command{Op: "rect", Rect: layout.Rect{X: x, Y: y, W: w, H: h}, Opacity: 1, Color: css.Color{R: 1, A: 1}}
}

// grouped puts commands in a group whose box is 20, 10, 40, 20.
func grouped(change func(*motion.Look), inside ...layout.Command) []layout.Command {
	l := motion.Still
	change(&l)
	g := &layout.Group{Look: l, Box: layout.Rect{X: 20, Y: 10, W: 40, H: 20}}
	return append(append([]layout.Command{{Op: "group-push", Group: g}}, inside...), layout.Command{Op: "group-pop"})
}

func prepared(t *testing.T, scale float64, commands ...layout.Command) Frame {
	t.Helper()
	p, err := NewPreparer(vkdevice.AtlasSize, 1)
	require.NoError(t, err)
	f, err := p.Prepare(commands, scale, 200, 100)
	require.NoError(t, err)
	return f
}

func TestStillGroupCostsNothing(t *testing.T) {
	f := prepared(t, 1, grouped(func(*motion.Look) {}, block(20, 10, 40, 20))...)
	require.Len(t, f.Quads, 1)
	require.Equal(t, "rect", f.Quads[0].Op)
	require.Len(t, prepared(t, 1, grouped(func(l *motion.Look) { l.Opacity = 1.1 }, block(20, 10, 40, 20))...).Quads, 1)
}

func TestGroupLook(t *testing.T) {
	f := prepared(t, 2, grouped(func(l *motion.Look) {
		l.Opacity, l.X, l.Y, l.ScaleX, l.ScaleY = 0.5, 0.25, -3, 0.5, 0.5
	}, block(20, 10, 40, 20))...)
	require.Len(t, f.Quads, 3)
	require.Equal(t, layout.Rect{X: 40, Y: 20, W: 80, H: 40}, f.Quads[1].Rect, "the content stays at its place")
	end := f.Quads[2]
	require.Equal(t, 0.5, end.Color.A)
	require.Equal(t, layout.Rect{X: 39, Y: 19, W: 83, H: 43}, end.From, "a margin for the edges")
	// The center, at 80, 40, goes by half a pixel and 6 pixels up.
	require.Equal(t, layout.Rect{X: 80.5 - 20.5, Y: 34 - 10.5, W: 41.5, H: 21.5}, end.Rect)
}

func TestGroupThatIsNotSeen(t *testing.T) {
	for name, change := range map[string]func(*motion.Look){
		"faded": func(l *motion.Look) { l.Opacity = 0 },
		"point": func(l *motion.Look) { l.ScaleX = 0 },
		"under": func(l *motion.Look) { l.ScaleY = -1 },
		"away":  func(l *motion.Look) { l.X = 500 },
		"cut":   func(l *motion.Look) { l.Cut.Left = 1 },

		"no place":      func(l *motion.Look) { l.X = math.NaN() },
		"no blur":       func(l *motion.Look) { l.Blur = math.NaN() },
		"endless blur":  func(l *motion.Look) { l.Blur = math.Inf(1) },
		"endless scale": func(l *motion.Look) { l.ScaleX = math.Inf(1) },
		"no opacity":    func(l *motion.Look) { l.Opacity = math.NaN() },
	} {
		require.Empty(t, prepared(t, 1, grouped(change, block(20, 10, 40, 20))...).Quads, name)
	}
	require.Empty(t, prepared(t, 1, grouped(func(l *motion.Look) { l.Opacity = 0.5 })...).Quads, "empty")
}

// A clip around a group is for the place where the look puts it: what comes from
// outside of the clip is there when it enters.
func TestClipAroundAGroup(t *testing.T) {
	clip := layout.Command{Op: "clip-push", Rect: layout.Rect{W: 30, H: 100}}
	commands := append([]layout.Command{clip}, grouped(func(l *motion.Look) { l.X = -20 }, block(20, 10, 40, 20))...)
	f := prepared(t, 1, append(commands, layout.Command{Op: "clip-pop"})...)
	require.Len(t, f.Quads, 3)
	require.Equal(t, 200.0, f.Quads[1].Clip.W)
	require.Equal(t, 30.0, f.Quads[2].Clip.W)
}

func TestCutKeepsWhatIsAroundOtherSides(t *testing.T) {
	r, box := layout.Rect{X: 0, Y: 0, W: 100, H: 100}, layout.Rect{X: 20, Y: 20, W: 60, H: 60}
	require.Equal(t, r, cutOut(r, box, motion.Cut{}))
	require.Equal(t, layout.Rect{X: 50, W: 50, H: 100}, cutOut(r, box, motion.Cut{Left: 0.5}))
	require.Equal(t, layout.Rect{W: 100, H: 65}, cutOut(r, box, motion.Cut{Bottom: 0.25}))
	require.Equal(t, layout.Rect{Y: 80, X: 80, W: 0, H: 20}, cutOut(r, box, motion.Cut{Left: 1, Top: 1, Right: 1}))
}

func TestUnbalancedGroups(t *testing.T) {
	p, err := NewPreparer(vkdevice.AtlasSize, 1)
	require.NoError(t, err)
	g := &layout.Group{Look: motion.Still}
	for name, commands := range map[string][]layout.Command{
		"open":    {{Op: "group-push", Group: g}},
		"no look": {{Op: "group-push"}},
		"closed":  {{Op: "group-pop"}},
		"crossed": {{Op: "group-push", Group: g}, {Op: "clip-push"}, {Op: "group-pop"}, {Op: "clip-pop"}},
	} {
		_, err := p.Prepare(commands, 1, 10, 10)
		require.Error(t, err, name)
	}
}

func passes(batches []vkdevice.Batch) (all []vkdevice.Pass) {
	for _, b := range batches {
		all = append(all, b.Pass)
	}
	return all
}

func TestGroupBatches(t *testing.T) {
	commands := []layout.Command{block(0, 0, 5, 5)}
	inner := grouped(func(l *motion.Look) { l.Blur = 4 }, block(20, 10, 10, 10))
	commands = append(commands, grouped(func(l *motion.Look) { l.Opacity = 0.5 }, append(inner, block(30, 10, 10, 10))...)...)
	commands = append(commands, block(0, 0, 5, 5), block(0, 0, 5, 5))
	instances, batches, stats := ListBatches(prepared(t, 1, commands...))
	require.Empty(t, stats.Skipped)
	const draw, begin, blur, end = vkdevice.PassDraw, vkdevice.PassBegin, vkdevice.PassBlur, vkdevice.PassEnd
	require.Equal(t, []vkdevice.Pass{draw, begin, begin, draw, blur, end, draw, end, draw}, passes(batches))
	next := uint32(0)
	for _, b := range batches {
		if b.Pass != begin {
			require.Equal(t, next, b.First)
			next += b.Count
		}
	}
	require.Len(t, instances, int(next))
	require.Equal(t, cap(instances), len(instances), "counted exactly")
}

func TestFlatten(t *testing.T) {
	solid := css.Color{G: 1, A: 1}
	shadow := func(inset bool) layout.Command {
		px := func(v float64) css.Length { return css.Length{Value: v, Unit: "px"} }
		c := block(20, 10, 40, 20)
		c.Op, c.Shadow = "shadow", &css.Shadow{Inset: inset, X: px(10), Y: px(10), Blur: px(4), Spread: px(2), Color: solid}
		return c
	}
	border := block(20, 10, 40, 20)
	border.Op, border.Widths = "border", layout.Edges{Top: 4, Right: 4, Bottom: 4, Left: 4}
	border.Colors = css.ColorSides{Top: solid, Right: solid, Bottom: solid, Left: solid}
	outline := border
	outline.Op, outline.Color = "outline", solid
	// Half as wide and a quarter as high, from the corner of the box, then 10 to the
	// right, at half the opacity.
	for name, tc := range map[string]struct {
		cmd   layout.Command
		check func(v vkdevice.Instance)
	}{
		"rect": {block(30, 14, 20, 8), func(v vkdevice.Instance) {
			require.Equal(t, [4]float32{35, 11, 10, 2}, v.Bounds)
		}},
		"shadow": {shadow(false), func(v vkdevice.Instance) {
			require.Equal(t, [4]float32{5, 2.5, 1, 0.5}, v.Shadow)
			require.Equal(t, [4]float32{30, 10, 20, 5}, v.Shape)
		}},
		"inset shadow": {shadow(true), func(v vkdevice.Instance) {
			require.Equal(t, [4]float32{5, 2.5, 1, 0.5}, v.Shadow)
		}},
		"border": {border, func(v vkdevice.Instance) {
			require.Equal(t, [4]float32{1, 2, 1, 2}, v.Widths)
			require.Equal(t, float32(0.5), v.Sides[2][3])
		}},
		"outline": {outline, func(v vkdevice.Instance) {
			require.Equal(t, [4]float32{28, 9, 24, 7}, v.Bounds)
			require.Equal(t, [4]float32{30, 10, 20, 5}, v.Shape)
		}},
	} {
		t.Run(name, func(t *testing.T) {
			commands := append(grouped(func(l *motion.Look) {
				l.Opacity, l.X, l.ScaleX, l.ScaleY, l.OriginX, l.OriginY, l.Blur = 0.5, 10, 0.5, 0.25, 0, 0, 3
			}, tc.cmd), block(0, 0, 5, 5))
			instances, batches, _ := ListBatches(prepared(t, 1, commands...))
			flat := Flatten(instances, batches)
			require.Len(t, flat, 2)
			tc.check(flat[0])
			require.Equal(t, float32(0.5), flat[0].Color[3])
			require.Equal(t, [4]float32{0, 0, 5, 5}, flat[1].Bounds)
		})
	}
}

func TestFlattenNestedAndCut(t *testing.T) {
	inner := grouped(func(l *motion.Look) { l.Opacity, l.X = 0.5, 10 }, block(20, 10, 40, 20))
	instances, batches, _ := ListBatches(prepared(t, 1, grouped(func(l *motion.Look) { l.Opacity, l.Y, l.Cut.Left = 0.5, 5, 0.5 }, inner...)...))
	flat := Flatten(instances, batches)
	require.Len(t, flat, 1)
	require.Equal(t, [4]float32{30, 15, 40, 20}, flat[0].Bounds)
	require.Equal(t, float32(0.25), flat[0].Color[3])
	require.Equal(t, float32(40), flat[0].Clip[0], "the left half of the box is hidden")
}

func TestFlattenWithoutGroups(t *testing.T) {
	instances, batches, _ := ListBatches(prepared(t, 1, block(0, 0, 5, 5), block(1, 1, 5, 5)))
	require.Equal(t, 2, len(Flatten(instances, batches)))
}
