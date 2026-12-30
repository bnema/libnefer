package render

import (
	"math"

	"bnema.dev/libnefer/gui/internal/css"
	"bnema.dev/libnefer/gui/internal/layout"
	"bnema.dev/libnefer/gui/internal/presentation/vkdevice"
	"bnema.dev/libnefer/gui/motion"
)

// openGroup is a group whose content is being prepared, at its place in the
// layout: a grid that only moves keeps its quads.
type openGroup struct {
	group *layout.Group
	first int         // its group-push in the quads
	clip  layout.Rect // around the group
	clips int         // open at its start
}

// still reports whether a group with that look is drawn like anything else. An
// opacity over 1, of a timing that overshoots, is 1.
func still(l motion.Look) bool {
	l.Opacity = min(l.Opacity, 1)
	return l == motion.Still
}

// close ends the group: a group-pop draws its picture as its look says. A group
// that cannot be seen is taken out.
func (g openGroup) close(quads []Quad, window layout.Rect, scale float64) []Quad {
	if still(g.group.Look) {
		return quads
	}
	l := g.group.Look
	alpha, sx, sy := min(max(l.Opacity, 0), 1), max(l.ScaleX, 0), max(l.ScaleY, 0)
	content := layout.Rect{}
	for i := range quads[g.first+1:] {
		q := &quads[g.first+1+i]
		if q.Op != "group-push" {
			content = union(content, intersect(q.Rect, q.Clip))
		}
	}
	all := l.Cut.Left+l.Cut.Right >= 1 || l.Cut.Top+l.Cut.Bottom >= 1
	if !(alpha > 0 && sx > 0 && sy > 0) || all || content.W == 0 || content.H == 0 {
		return quads[:g.first]
	}
	blur := max(l.Blur, 0) * scale
	if blur < 0.1 { // nothing to see, and too little for the weights of the shader
		blur = 0
	}
	pad := 1 + math.Ceil(blurReach*blur) // the edges fade into nothing
	from := intersect(window, layout.Rect{X: math.Floor(content.X) - pad, Y: math.Floor(content.Y) - pad, W: math.Ceil(content.W) + 2*pad + 1, H: math.Ceil(content.H) + 2*pad + 1})
	box := physical(g.group.Box, scale)
	seen := cutOut(from, box, l.Cut)
	ox, oy := box.X+box.W*l.OriginX, box.Y+box.H*l.OriginY
	place := func(r layout.Rect) layout.Rect {
		return layout.Rect{X: ox + (r.X-ox)*sx + l.X*scale, Y: oy + (r.Y-oy)*sy + l.Y*scale, W: r.W * sx, H: r.H * sy}
	}
	to, shape := place(from), place(seen)
	// Written so that what is not a number is left out too.
	if v := intersect(g.clip, intersect(to, shape)); !(v.W > 0 && v.H > 0) {
		return quads[:g.first]
	}
	quads[g.first].From = from
	return append(quads, Quad{Op: "group-pop", Rect: to, Clip: g.clip, Color: css.Color{R: 1, G: 1, B: 1, A: alpha}, Shape: shape, Shadow: [4]float64{2: blur}, From: from})
}

// blurReach is how far a blur spreads, in radiuses, as in list.frag.
const blurReach = 3

// cutOut takes from r what a cut hides of box. A side that is not cut keeps what
// is drawn out of the box, such as a shadow.
func cutOut(r, box layout.Rect, c motion.Cut) layout.Rect {
	left, top, right, bottom := r.X, r.Y, r.X+r.W, r.Y+r.H
	if c.Left > 0 {
		left = max(left, box.X+box.W*c.Left)
	}
	if c.Top > 0 {
		top = max(top, box.Y+box.H*c.Top)
	}
	if c.Right > 0 {
		right = min(right, box.X+box.W*(1-c.Right))
	}
	if c.Bottom > 0 {
		bottom = min(bottom, box.Y+box.H*(1-c.Bottom))
	}
	return layout.Rect{X: left, Y: top, W: max(0, right-left), H: max(0, bottom-top)}
}

func union(a, b layout.Rect) layout.Rect {
	if a.W == 0 || a.H == 0 {
		return b
	}
	if b.W == 0 || b.H == 0 {
		return a
	}
	x, y := min(a.X, b.X), min(a.Y, b.Y)
	return layout.Rect{X: x, Y: y, W: max(a.X+a.W, b.X+b.W) - x, H: max(a.Y+a.H, b.Y+b.H) - y}
}

// groupInstance is the picture of a group. UV is in pixels of the window.
func groupInstance(q *Quad) vkdevice.Instance {
	v := vkdevice.Instance{
		Bounds: vec(q.Rect), Clip: vec(q.Clip), Shape: vec(q.Shape),
		Color:     [4]float32{1, 1, 1, float32(q.Color.A)},
		UV:        [4]float32{float32(q.From.X), float32(q.From.Y), float32(q.From.X + q.From.W), float32(q.From.Y + q.From.H)},
		KindLayer: [4]float32{8},
	}
	v.Sides[0] = v.UV // where the picture can be read
	return v
}

// appendGroupEnd ends a group. A blur is done one way in a picture of its own,
// then the other way with the look.
func appendGroupEnd(out []vkdevice.Instance, batches []vkdevice.Batch, q *Quad) ([]vkdevice.Instance, []vkdevice.Batch) {
	last := groupInstance(q)
	if blur := float32(q.Shadow[2]); blur > 0 {
		across := last
		across.Bounds, across.Clip, across.Shape = vec(q.From), vec(q.From), vec(q.From)
		across.Color[3] = 1
		across.Shadow = [4]float32{1, 0, blur}
		last.Shadow = [4]float32{0, 1, blur}
		batches = append(batches, vkdevice.Batch{Pass: vkdevice.PassBlur, First: uint32(len(out)), Count: 1, Area: area(q.From)})
		out = append(out, across)
	}
	batches = append(batches, vkdevice.Batch{Pass: vkdevice.PassEnd, First: uint32(len(out)), Count: 1})
	return append(out, last), batches
}

func vec(r layout.Rect) [4]float32 {
	return [4]float32{float32(r.X), float32(r.Y), float32(r.W), float32(r.H)}
}

func area(r layout.Rect) [4]int32 {
	return [4]int32{int32(r.X), int32(r.Y), int32(r.W), int32(r.H)}
}

// Flatten draws the groups without pictures of their own, for a program that
// draws the instances itself: each quad gets the look of its groups. What
// overlaps in a group that fades then shows through, and nothing is blurred. It
// changes the instances in place and returns them without those of the groups.
func Flatten(instances []vkdevice.Instance, batches []vkdevice.Batch) []vkdevice.Instance {
	var open []int
	out := instances[:0]
	for _, b := range batches {
		switch b.Pass {
		case vkdevice.PassBegin:
			open = append(open, len(out))
		case vkdevice.PassEnd:
			first := open[len(open)-1]
			open = open[:len(open)-1]
			group := instances[b.First]
			for i := range out[first:] {
				flatten(&out[first+i], &group)
			}
		case vkdevice.PassDraw:
			out = append(out, instances[b.First:b.First+b.Count]...)
		}
	}
	return out
}

func flatten(v, group *vkdevice.Instance) {
	sx := group.Bounds[2] / (group.UV[2] - group.UV[0])
	sy := group.Bounds[3] / (group.UV[3] - group.UV[1])
	place := func(r [4]float32) [4]float32 {
		return [4]float32{group.Bounds[0] + (r[0]-group.UV[0])*sx, group.Bounds[1] + (r[1]-group.UV[1])*sy, r[2] * sx, r[3] * sy}
	}
	v.Bounds, v.Shape = place(v.Bounds), place(v.Shape)
	v.Clip = common(common(place(v.Clip), group.Clip), group.Shape)
	v.Color[3] *= group.Color[3]
	if v.KindLayer[0] == 2 { // the sides of a border have their colors
		for i := range v.Sides {
			v.Sides[i][3] *= group.Color[3]
		}
	}
	size := min(sx, sy)
	for i := range v.Radii {
		v.Radii[i] *= size
	}
	v.Shadow = [4]float32{v.Shadow[0] * sx, v.Shadow[1] * sy, v.Shadow[2] * size, v.Shadow[3] * size}
	v.Widths = [4]float32{v.Widths[0] * sy, v.Widths[1] * sx, v.Widths[2] * sy, v.Widths[3] * sx}
}

func common(a, b [4]float32) [4]float32 {
	x, y := max(a[0], b[0]), max(a[1], b[1])
	return [4]float32{x, y, max(0, min(a[0]+a[2], b[0]+b[2])-x), max(0, min(a[1]+a[3], b[1]+b[3])-y)}
}
