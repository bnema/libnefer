package ui

import (
	"math"
	"slices"
	"time"

	"bnema.dev/libnefer/gui/internal/layout"
	"bnema.dev/libnefer/gui/motion"
)

// The layout never waits for an animation: what is built is at its place at once,
// for the input too. Only the picture moves, as a group of the display list whose
// look changes.

// Motion is how a Renderer animates. The zero value has the normal speed.
type Motion struct {
	// Off shows every change at once, for users who want less motion.
	Off bool
	// Slow makes all animations that many times longer, to look at them. 0 is 1.
	Slow float64
	// How menus, dialogs and tooltips come and go: at once by default. The
	// backdrop of a dialog fades meanwhile.
	Menu, Dialog, Tooltip motion.Transition
}

func (m *Motion) speed() float64 {
	switch {
	case m.Off:
		return 0
	case m.Slow > 0:
		return 1 / m.Slow
	}
	return 1
}

// MotionOption is the concrete type of Transition, Leaving, Glide, Morph, Shared and
// Look.
// It belongs to every option family. Exported only so the root facade can return
// it.
type MotionOption struct {
	kind       motionKind
	key        string
	transition motion.Transition // the timing of the others is In.Timing
	look       motion.Look
}

type motionKind uint8

const (
	motionTransition motionKind = iota
	motionGlide
	motionMorph
	motionShared
	motionLook
	motionLeaving
)

func (MotionOption) container(*element)   {}
func (MotionOption) button(*element)      {}
func (MotionOption) edit(*element)        {}
func (MotionOption) valueOption(*element) {}
func (MotionOption) press(*element)       {}
func (MotionOption) heading(*element)     {}
func (MotionOption) menu(*element)        {}
func (MotionOption) item(*element)        {}

// Transition, Leaving, Glide, Morph, Shared and Look are documented in the root
// package.
func Transition(t motion.Transition) MotionOption {
	return MotionOption{kind: motionTransition, transition: t}
}
func Leaving(p motion.Phase) MotionOption {
	return MotionOption{kind: motionLeaving, transition: motion.Transition{Out: p}}
}
func Glide(t motion.Timing) MotionOption { return timed(motionGlide, "", t) }
func Morph(t motion.Timing) MotionOption { return timed(motionMorph, "", t) }
func Shared(key string, t motion.Timing) MotionOption {
	return timed(motionShared, key, t)
}
func Look(l motion.Look) MotionOption { return MotionOption{kind: motionLook, look: l} }

func timed(kind motionKind, key string, t motion.Timing) MotionOption {
	return MotionOption{kind: kind, key: key, transition: motion.Transition{In: motion.Phase{Timing: t}}}
}

// motionSpec is what the options of an element ask for.
type motionSpec struct {
	transition  motion.Transition
	glide       motion.Timing
	glides      bool
	stretches   bool // it glides with its size
	shared      string
	sharedAt    motion.Timing
	look        motion.Look
	hasLook     bool
	everywhere  bool // it plays even when its parent comes or goes with it
	transitions bool
}

func (o MotionOption) apply(e *element) {
	if o.kind == motionLeaving { // it does not move itself
		if e.leaving == nil {
			e.leaving = new(motion.Phase)
		}
		*e.leaving, e.leads = o.transition.Out, true
		return
	}
	s := e.motions()
	switch o.kind {
	case motionTransition:
		s.transition, s.transitions = o.transition, true
	case motionGlide, motionMorph:
		s.glide, s.glides, s.stretches = o.transition.In.Timing, true, o.kind == motionMorph
	case motionShared:
		s.shared, s.sharedAt = o.key, o.transition.In.Timing
	case motionLook:
		s.look, s.hasLook = o.look, true
	}
}

// motions returns the motion of e to fill. Its storage stays with the element of
// the arena.
func (e *element) motions() *motionSpec {
	if e.motion == nil {
		e.motion = new(motionSpec)
	}
	if !e.moves {
		*e.motion, e.moves = motionSpec{}, true
	}
	return e.motion
}

// animated gives n, built by a component, the transition t of the Renderer, or leaves
// it the one of its own options. It returns the one it has.
func (f *Frame) animated(n Node, t motion.Transition) motion.Transition {
	if !n.valid() {
		return t
	}
	if e := n.element; e.moves && e.motion.transitions {
		e.motion.everywhere = true
		return e.motion.transition
	}
	if t.In.Effect != nil || t.Out.Effect != nil {
		s := n.element.motions()
		s.transition, s.transitions, s.everywhere = t, true, true
	}
	return t
}

// fading is a fade that takes the time of t.
func fading(t motion.Transition) motion.Transition {
	for _, p := range [2]*motion.Phase{&t.In, &t.Out} {
		if p.Effect != nil {
			p.Effect = motion.Fade()
		}
	}
	return t
}

// mover is the state of an element that is animated, and of its picture once it is
// gone.
type mover struct {
	id    string
	spec  motionSpec
	group layout.Group
	seen  uint64 // last frame that laid it out, 0 for none

	show     motion.Value // 0 when gone, 1 in the natural state
	effect   motion.Effect
	rest     motion.Look  // what the look had more when effect replaced another one
	restLeft motion.Value // the part of it that is left

	x, y, w, h motion.Value // where it is seen, from origin
	place      layout.Rect  // its box, from origin
	origin     point        // of the content of its parent, scrolled

	e *element // of the frame that laid it out last

	// Once it is gone:
	commands []layout.Command
	parent   string   // nearest ancestor that is still there
	before   []string // the siblings that were after it
	inParent bool     // parent is the one it was in: it follows its content
	shift    point    // how far that went
	again    bool     // it is back while its heir still faded in
	inherits bool     // it took over from another one
	within   bool     // it goes away in the picture of another one
	inner    []*mover // in its picture, that go away in their own way
	heir     *mover   // it has the same Shared key, and goes on from its place
}

type point struct{ x, y float64 }

const (
	showPrecision  = 1e-4 // a tenth of a pixel for a move of a thousand
	placePrecision = 0.02
)

// movers are the animations of a runtime.
type movers struct {
	config  Motion
	all     map[string]*mover
	styles  map[string]*styleMotion // of the elements with a CSS transition
	ghosts  []*mover                // that are gone, as long as they are seen
	clock   time.Time
	last    time.Time           // real time of clock
	active  bool                // some mover was moving in the last frame
	view    bool                // the last view asked for its next frame, see Frame.Animate
	fresh   []*mover            // reused by animate
	missing []*mover            // the same
	raised  []*mover            // the same
	slots   map[rest]int        // by the end of a list, for slotBefore; reused
	built   map[string]*element // by id, of the frame, for drawGhosts; reused
}

// longest is the most that the clock advances in a frame while something moves:
// after a slow frame, the movement goes on instead of jumping.
const longest = 50 * time.Millisecond

// tick advances the clock of the animations to a frame at now.
func (m *movers) tick(now time.Time) {
	switch d := max(0, now.Sub(m.last)); {
	case m.last.IsZero():
		m.clock = now
	case m.config.Off:
		m.clock = m.clock.Add(24 * time.Hour) // what still moves ends
	default:
		if m.active || m.view {
			d = min(d, longest)
		}
		m.clock = m.clock.Add(time.Duration(float64(d) * m.config.speed()))
	}
	m.last = now
}

// timing is t, or nothing when animations are off.
func (m *movers) timing(t motion.Timing) motion.Timing {
	if m.config.Off {
		return motion.Timing{}
	}
	return t
}

// Animate moves v to target, from now on when target is another one than before,
// and returns v at this frame. While v moves, frames follow each other. Call it in
// each frame that shows v; v.Set gives v a value at once.
func (f *Frame) Animate(v *motion.Value, target float64, t motion.Timing) float64 {
	if f.owner == nil || f.owner.measuring {
		return target
	}
	m := &f.owner.motion
	v.To(target, m.timing(t), m.clock)
	if v.Moving(m.clock) {
		f.animating = true
	}
	return v.At(m.clock)
}

// Clock is the time of the animations at this frame, for the methods of a
// motion.Value. It follows Motion.Slow.
func (f *Frame) Clock() time.Time {
	if f.owner == nil {
		return f.now
	}
	return f.owner.motion.clock
}

// mover returns the state of an element, before its layout.
func (m *movers) mover(id string) *mover {
	if v := m.all[id]; v != nil {
		return v
	}
	if m.all == nil {
		m.all = make(map[string]*mover)
	}
	v := &mover{id: id}
	if i := slices.IndexFunc(m.ghosts, func(g *mover) bool { return g.id == id }); i >= 0 {
		g := m.ghosts[i]
		m.ghosts = slices.Delete(m.ghosts, i, i+1)
		if v.again = g.heir != nil; !v.again {
			v = g // it is back before it was gone
		}
		for _, in := range g.inner {
			in.commands = []layout.Command{}
			m.all[in.id] = in
		}
	}
	m.all[id] = v
	return v
}

// begin replaces the effect of a mover, at the look it has.
func (v *mover) begin(p motion.Phase, target float64, t motion.Timing, now time.Time) {
	old := cornered(v.effectLook(now), v.group.Box)
	v.effect = p.Effect
	v.show.Precision = showPrecision
	v.restLeft.Set(0)
	v.rest = less(old, cornered(v.effectLook(now), v.group.Box))
	if v.rest != (motion.Look{}) {
		v.restLeft.Set(1)
		v.restLeft.To(0, motion.Tween(t.Delay+t.Duration, nil), now)
	}
	v.show.To(target, t, now)
}

// effectLook is the look of the transition.
func (v *mover) effectLook(now time.Time) motion.Look {
	l := motion.Still
	if v.effect != nil && (v.show.Moving(now) || v.show.Target() != 1) {
		l = v.effect(v.show.At(now), motion.Box{W: v.group.Box.W, H: v.group.Box.H})
	}
	if k := v.restLeft.At(now); k != 0 {
		l = more(cornered(l, v.group.Box), v.rest, k)
	}
	return l
}

// cornered is the same look with the top left corner as its origin, so that looks can
// be compared.
func cornered(l motion.Look, box layout.Rect) motion.Look {
	l.X += l.OriginX * box.W * (1 - l.ScaleX)
	l.Y += l.OriginY * box.H * (1 - l.ScaleY)
	l.OriginX, l.OriginY = 0, 0
	return l
}

// composed applies the look b to what has the look a, each with its own origin.
func composed(a, b motion.Look, box layout.Rect) motion.Look {
	if b.ScaleX == 1 && b.ScaleY == 1 || a.ScaleX == 1 && a.ScaleY == 1 && a.X == 0 && a.Y == 0 {
		return a.With(b)
	}
	a, b = cornered(a, box), cornered(b, box)
	l := a.With(b)
	l.X, l.Y = a.X*b.ScaleX+b.X, a.Y*b.ScaleY+b.Y
	return l
}

// less is a - b, without the origin. more is a + k·b.
func less(a, b motion.Look) motion.Look {
	return motion.Look{
		Opacity: a.Opacity - b.Opacity, X: a.X - b.X, Y: a.Y - b.Y, ScaleX: a.ScaleX - b.ScaleX, ScaleY: a.ScaleY - b.ScaleY, Blur: a.Blur - b.Blur,
		Cut: motion.Cut{Top: a.Cut.Top - b.Cut.Top, Right: a.Cut.Right - b.Cut.Right, Bottom: a.Cut.Bottom - b.Cut.Bottom, Left: a.Cut.Left - b.Cut.Left},
	}
}

func more(a, b motion.Look, k float64) motion.Look {
	a.Opacity, a.X, a.Y = a.Opacity+k*b.Opacity, a.X+k*b.X, a.Y+k*b.Y
	a.ScaleX, a.ScaleY, a.Blur = a.ScaleX+k*b.ScaleX, a.ScaleY+k*b.ScaleY, a.Blur+k*b.Blur
	a.Cut = motion.Cut{Top: a.Cut.Top + k*b.Cut.Top, Right: a.Cut.Right + k*b.Cut.Right, Bottom: a.Cut.Bottom + k*b.Cut.Bottom, Left: a.Cut.Left + k*b.Cut.Left}
	return a
}

// put places it at once.
func (v *mover) put(r layout.Rect) {
	for i, axis := range [4]*motion.Value{&v.x, &v.y, &v.w, &v.h} {
		axis.Precision = placePrecision
		axis.Set([4]float64{r.X, r.Y, r.W, r.H}[i])
	}
}

// seenAt is where it is seen in the window.
func (v *mover) seenAt(now time.Time) layout.Rect {
	return layout.Rect{X: v.origin.x + v.x.At(now), Y: v.origin.y + v.y.At(now), W: v.w.At(now), H: v.h.At(now)}
}

// step gives the group its look at now, and reports whether it still moves.
func (v *mover) step(now time.Time) (moving bool) {
	if v.heir != nil {
		box, at := v.group.Box, v.heir.seenAt(now)
		l := motion.Still
		// Its shape is not quite that of its heir: it is gone at the end.
		l.Opacity = min(1, 4*(1-min(v.heir.show.At(now), 1)))
		if v.spec.hasLook {
			l = l.With(v.spec.look)
		}
		v.group.Look = placed(l, box, at.X-box.X, at.Y-box.Y, ratio(at.W, box.W), ratio(at.H, box.H))
		return v.heir.travels(now) || v.heir.show.Moving(now)
	}
	l := v.effectLook(now)
	moving = v.show.Moving(now) || v.restLeft.Moving(now)
	if v.spec.hasLook {
		l = composed(l, v.spec.look, v.group.Box)
	}
	dx, dy, sx, sy := v.shift.x, v.shift.y, 1.0, 1.0
	if v.travels(now) || v.commands != nil { // else it is there, whatever the rounding
		moving = v.travels(now) || moving
		dx, dy = dx+v.x.At(now)-v.place.X, dy+v.y.At(now)-v.place.Y
		sx, sy = ratio(v.w.At(now), v.place.W), ratio(v.h.At(now), v.place.H)
	}
	v.group.Look = placed(l, v.group.Box, dx, dy, sx, sy)
	for _, in := range v.inner {
		moving = in.step(now) || moving
	}
	return moving
}

// travels reports whether it is on its way to its place.
func (v *mover) travels(now time.Time) bool {
	return v.x.Moving(now) || v.y.Moving(now) || v.w.Moving(now) || v.h.Moving(now)
}

func ratio(size, natural float64) float64 {
	if natural <= 0 {
		return 1
	}
	return max(0, size/natural)
}

// placed applies a move and a scaling of the whole box after a look.
func placed(l motion.Look, box layout.Rect, dx, dy, sx, sy float64) motion.Look {
	if dx == 0 && dy == 0 && sx == 1 && sy == 1 {
		if l.ScaleX == 1 && l.ScaleY == 1 {
			// The origin says nothing then: it must not cost a picture.
			l.OriginX, l.OriginY = motion.Still.OriginX, motion.Still.OriginY
		}
		return l
	}
	l = cornered(l, box)
	l.X, l.Y, l.ScaleX, l.ScaleY = l.X*sx+dx, l.Y*sy+dy, l.ScaleX*sx, l.ScaleY*sy
	return l
}

// tryStep is stepMotion, which calls effects of the application: a panic there leaves
// the runtime unlocked, as in a build.
func (r *runtime) tryStep(now time.Time) (stepped bool) {
	returned := false
	defer func() {
		if !returned {
			r.mu.Unlock()
			r.Redraw()
		}
	}()
	stepped = r.stepMotion(now)
	returned = true
	return stepped
}

// stop forgets all that moves, when there is nothing to draw it in.
func (m *movers) stop() {
	clear(m.all)
	m.ghosts, m.active = nil, false
}

// stepMotion prepares the next frame of the animations without a view, when
// nothing else changed. It reports false when a view is needed.
func (r *runtime) stepMotion(now time.Time) bool {
	m := &r.motion
	m.tick(now)
	m.active = false
	for _, v := range m.all {
		m.active = v.step(m.clock) || m.active
	}
	for _, g := range m.ghosts {
		if !g.step(m.clock) {
			m.active = true
			return false // its picture goes
		}
		m.active = true
	}
	if r.deadline = r.viewDeadline; m.active {
		r.deadline = now
	}
	return true
}

// animate follows the layout of a frame, before it replaces the one of the last
// frame: what came, moved and went away.
func (r *runtime) animate(f *Frame, out *layout.Output) {
	m := &r.motion
	restyled := r.committedStyles != nil && r.committedStyles != f.styles
	if restyled {
		m.ghosts = nil // their text has the fonts of before
	}
	m.active = false
	if len(m.all) == 0 && len(m.ghosts) == 0 {
		return
	}
	r.motionIndex.reset()
	resized := r.outputSize != layout.Size{W: r.width, H: r.height} || r.outputScale != r.scale
	m.fresh, m.missing = m.fresh[:0], m.missing[:0]
	r.follow(f.root, f.generation, out.Tree, resized)
	for id, v := range m.all {
		if v.seen != f.generation {
			delete(m.all, id)
			m.missing = append(m.missing, v)
		}
	}
	if len(m.missing) > 0 && !restyled {
		r.leave(f.root, out.Tree)
	}
	for _, v := range m.fresh {
		r.enter(v)
	}
	for _, v := range m.all {
		m.active = v.step(m.clock) || m.active
	}
	r.raise(f, out)
	r.drawGhosts(f, out)
	clear(m.fresh)
	clear(m.missing)
}

// follow finds the places of the elements that are animated.
func (r *runtime) follow(e *element, generation uint64, tree *layout.Result, resized bool) {
	if e.moves {
		id := idKey(e.identity)
		if n, v := r.motionIndex.find(tree, id), r.motion.all[id]; n != nil && v != nil {
			v.e = e
			var origin point
			if e.parent != nil {
				origin = contentOrigin(r.motionIndex.find(tree, idKey(e.parent.identity)))
			}
			r.settle(v, n.Border, origin, resized)
			v.seen = generation
		}
	}
	for _, child := range e.children {
		r.follow(child, generation, tree, resized)
	}
}

// contentOrigin is where the content of a box starts, scrolled.
func contentOrigin(n *layout.Result) point {
	if n == nil {
		return point{}
	}
	return point{n.Content.X - n.ScrollX, n.Content.Y - n.ScrollY}
}

// settle gives a mover its place in the layout.
func (r *runtime) settle(v *mover, border layout.Rect, origin point, resized bool) {
	m := &r.motion
	place := layout.Rect{X: border.X - origin.x, Y: border.Y - origin.y, W: border.W, H: border.H}
	v.group.Box, v.origin = border, origin
	defer func() { v.place = place }()
	switch {
	case v.commands != nil: // it is back
		*v = mover{id: v.id, e: v.e, spec: v.spec, group: v.group, origin: origin, show: v.show, effect: v.effect, rest: v.rest, restLeft: v.restLeft, x: v.x, y: v.y, w: v.w, h: v.h, place: v.place}
		if v.effect == nil { // its heir had its picture
			v.show.Set(1)
		}
		v.begin(v.spec.transition.In, 1, m.timing(v.spec.transition.In.Timing), m.clock)
	case v.seen == 0:
		v.put(place)
		m.fresh = append(m.fresh, v)
		return
	}
	if v.goesTo(place) {
		return
	}
	t, on := v.spec.glide, v.spec.glides
	if !on && v.spec.shared != "" && v.travels(m.clock) {
		t, on = v.spec.sharedAt, true
	}
	if !on || resized {
		v.put(place)
		return
	}
	v.x.To(place.X, m.timing(t), m.clock)
	v.y.To(place.Y, m.timing(t), m.clock)
	if v.spec.stretches || v.spec.shared != "" {
		v.w.To(place.W, m.timing(t), m.clock)
		v.h.To(place.H, m.timing(t), m.clock)
	} else {
		v.w.Set(place.W)
		v.h.Set(place.H)
	}
}

// goesTo reports whether a place is the one it goes to already. The scroll offset is in
// both, and leaves a rounding error.
func (v *mover) goesTo(r layout.Rect) bool {
	near := func(a, b float64) bool { return math.Abs(a-b) < placePrecision }
	return near(r.X, v.x.Target()) && near(r.Y, v.y.Target()) && near(r.W, v.w.Target()) && near(r.H, v.h.Target())
}

// around is the element that the one of a transition comes and goes in. A layer is
// not one: it is there for what it holds.
func around(e *element) *element {
	p := e.parent
	for p != nil && p.layer {
		p = p.parent
	}
	return p
}

// enter begins the transition of an element that was not in the last frame.
func (r *runtime) enter(v *mover) {
	if v.inherits {
		return
	}
	v.show.Precision = showPrecision
	v.show.Set(1)
	in, old := v.spec.transition.In, r.output.Tree
	if in.Effect == nil || old == nil || r.outputIndex.find(old, v.id) != nil {
		return
	}
	if p := around(v.e); !v.spec.everywhere && p != nil && r.outputIndex.find(old, idKey(p.identity)) == nil {
		return // it came with its parent
	}
	v.effect = in.Effect
	v.show.Set(0)
	v.show.To(1, r.motion.timing(in.Timing), r.motion.clock)
}

// leave keeps the pictures of what is not in the new frame, whose layout is tree,
// in the order they were drawn in: those that hold others come first.
func (r *runtime) leave(root *element, tree *layout.Result) {
	m := &r.motion
	gone := make(map[*layout.Group]*mover, len(m.missing))
	for _, v := range m.missing {
		gone[&v.group] = v
	}
	heirs := make(map[string]*mover)
	for _, v := range m.fresh {
		if v.spec.shared != "" && heirs[v.spec.shared] == nil {
			heirs[v.spec.shared] = v
		}
	}
	parents := make(map[*identity]*element)
	built := func(id *identity) *element {
		e, ok := parents[id]
		if !ok {
			e = findPath(root, idKey(id))
			parents[id] = e
		}
		return e
	}
	// Those that have an heir are found first: no other picture has them.
	display := r.output.Display
	for i := range display {
		v := gone[display[i].Group]
		if v == nil || v.commands != nil || v.e == nil || v.spec.shared == "" || r.motionIndex.find(tree, v.id) != nil {
			continue
		}
		if heir := heirs[v.spec.shared]; heir != nil && !heir.inherits {
			r.inherit(heir, v)
			// The one it had faded in over goes: its own picture is whole.
			m.ghosts = slices.DeleteFunc(m.ghosts, func(g *mover) bool { return g.heir == v })
		}
	}
	var beside survivors
	for i := range display {
		v := gone[display[i].Group]
		switch {
		case v == nil:
			continue
		case v.heir != nil:
			v.keep(display[i+1:], gone)
			m.ghosts = append(m.ghosts, v)
			continue
		case v.commands != nil: // it was gone already, and is built out of sight
			if len(v.commands) > 0 {
				m.ghosts = append(m.ghosts, v)
			}
			continue
		case v.e == nil || v.within || r.motionIndex.find(tree, v.id) != nil:
			continue // in a picture that it is a part of, see keep, or it only lost its options
		case !r.goes(v, v.e, built, tree, &beside):
			continue
		}
		v.keep(display[i+1:], gone)
		m.goAway(v)
		for _, in := range v.inner {
			m.goAway(in)
		}
		if len(v.commands) > 0 {
			m.ghosts = append(m.ghosts, v)
		}
	}
}

// goAway begins the exit of a mover.
func (m *movers) goAway(v *mover) {
	out := v.spec.transition.Out
	v.begin(out, 0, m.timing(out.Timing), m.clock)
}

// survivors are the children of an element of the last frame that are still there.
type survivors struct {
	of  *element
	at  []int // their indexes, in order
	ids []string
}

// after returns the ids of those after the child at index i.
func (s *survivors) after(p *element, i int, there func(*element) bool) []string {
	if s.of != p {
		*s = survivors{of: p}
		for j, child := range p.children {
			if there(child) {
				s.at, s.ids = append(s.at, j), append(s.ids, idKey(child.identity))
			}
		}
	}
	k, _ := slices.BinarySearch(s.at, i+1)
	return s.ids[k:]
}

// goes reports whether an element that is not there any more goes away with a
// transition, and notes where its picture stays. built finds an element of the new
// frame.
func (r *runtime) goes(v *mover, old *element, built func(*identity) *element, tree *layout.Result, beside *survivors) bool {
	there := func(e *element) bool { return r.motionIndex.find(tree, idKey(e.identity)) != nil }
	p := around(old)
	for p != nil && !there(p) {
		if !v.spec.everywhere {
			return false // it goes with its parent
		}
		p = p.parent
	}
	if p == nil {
		return false
	}
	if now := built(old.parent.identity); now != nil && now.leads {
		v.spec.transition.Out = *now.leaving
	}
	if v.spec.transition.Out.Effect == nil {
		return false
	}
	v.parent, v.inParent = idKey(p.identity), p == old.parent
	at := old
	for at.parent != nil && at.parent != p {
		at = at.parent
	}
	v.before = beside.after(p, slices.Index(p.children, at), there)
	return true
}

// inherit makes heir go on from where v is seen. The picture of v stays under it
// until it has faded in.
func (r *runtime) inherit(heir, v *mover) {
	m := &r.motion
	t := m.timing(heir.spec.sharedAt)
	heir.x, heir.y, heir.w, heir.h = v.x, v.y, v.w, v.h
	heir.x.Shift(v.origin.x - heir.origin.x)
	heir.y.Shift(v.origin.y - heir.origin.y)
	heir.x.To(heir.place.X, t, m.clock)
	heir.y.To(heir.place.Y, t, m.clock)
	heir.w.To(heir.place.W, t, m.clock)
	heir.h.To(heir.place.H, t, m.clock)
	heir.effect, heir.show.Precision, heir.inherits = motion.Fade(), showPrecision, true
	if heir.show.Set(0); heir.again {
		heir.show.Set(1 - v.show.At(m.clock)) // the same mix of both, the other way
	}
	heir.show.To(1, t, m.clock)
	v.heir, v.effect = heir, nil
}

// keep copies the picture of v from what follows its group-push. The groups in it
// stop where they are, except those of gone that go away in their own way, or that have
// an heir.
func (v *mover) keep(display []layout.Command, gone map[*layout.Group]*mover) {
	display = display[:groupEnd(display)]
	v.commands = make([]layout.Command, 0, len(display))
	for i := 0; i < len(display); i++ {
		if in := gone[display[i].Group]; in != nil && in.heir != nil {
			i += groupEnd(display[i+1:]) + 1 // its heir has its picture
			continue
		}
		v.commands = append(v.commands, display[i])
	}
	for i := range v.commands {
		c := &v.commands[i]
		c.ID = "" // nothing looks for it any more
		if c.Shadow != nil {
			shadow := *c.Shadow
			c.Shadow = &shadow
		}
		c.Runs = slices.Clone(c.Runs)
		for j := range c.Runs {
			c.Runs[j].Glyphs = slices.Clone(c.Runs[j].Glyphs)
		}
		if c.Cells != nil {
			paint := *c.Cells
			if paint.Grid != nil { // the application has it back
				grid := *paint.Grid
				grid.Cells = slices.Clone(grid.Cells)
				paint.Grid = &grid
			}
			c.Cells = &paint
		}
		if c.Group == nil {
			continue
		}
		if in := gone[c.Group]; in != nil && v.heir == nil && in.spec.everywhere && in.spec.transition.Out.Effect != nil {
			in.within = true
			v.inner = append(v.inner, in)
			continue
		}
		group := *c.Group
		c.Group = &group
	}
}

// raise draws what takes over from another element after its siblings: it can cross
// them on its way. Several of them keep their order.
func (r *runtime) raise(f *Frame, out *layout.Output) {
	m := &r.motion
	raised := m.raised[:0]
	for _, v := range m.all {
		if v.spec.shared != "" && v.e != nil && v.e.parent != nil && v.travels(m.clock) {
			raised = append(raised, v)
		}
	}
	if m.raised = raised; len(raised) == 0 {
		return
	}
	defer clear(raised)
	at := func(v *mover) int {
		return slices.IndexFunc(out.Display, func(c layout.Command) bool { return c.Group == &v.group })
	}
	slices.SortFunc(raised, func(a, b *mover) int { return at(a) - at(b) })
	for _, v := range raised {
		from := at(v)
		if from < 0 {
			continue
		}
		size := groupEnd(out.Display[from+1:]) + 2
		r.indexPaint(f.root, out)
		if to := r.endOf(v.e.parent, len(out.Display)); to > from+size {
			group := slices.Clone(out.Display[from : from+size])
			copy(out.Display[from:], out.Display[from+size:to])
			copy(out.Display[to-size:], group)
		}
	}
}

// endOf returns the display index after all that e holds.
func (r *runtime) endOf(e *element, end int) int {
	if sp, ok := r.paintIndex[idKey(e.identity)]; ok && sp.pop >= 0 {
		return sp.pop
	}
	return r.slotAfter(e, end)
}

// groupEnd returns the index of the group-pop of the group whose content display
// begins with.
func groupEnd(display []layout.Command) int {
	depth := 1
	for i := range display {
		switch display[i].Op {
		case "group-push":
			depth++
		case "group-pop":
			if depth--; depth == 0 {
				return i
			}
		}
	}
	return len(display)
}

// drawGhosts puts the pictures of what is gone in the display list, where they
// were, and forgets those that are not seen any more.
func (r *runtime) drawGhosts(f *Frame, out *layout.Output) {
	m := &r.motion
	if len(m.ghosts) == 0 {
		return
	}
	r.indexPaint(f.root, out)
	if m.built == nil {
		m.built, m.slots = make(map[string]*element), make(map[rest]int)
	}
	index(m.built, f.root)
	defer clear(m.built)
	clear(m.slots)
	r.paintCmds, r.deferred = r.paintCmds[:0], r.deferred[:0]
	kept := m.ghosts[:0]
	for _, g := range m.ghosts {
		at := r.ghostSlot(g, f, out)
		if at < 0 || r.motionIndex.find(out.Tree, g.id) != nil || !g.step(m.clock) {
			continue
		}
		start := len(r.paintCmds)
		r.paintCmds = append(r.paintCmds, layout.Command{Op: "group-push", Group: &g.group})
		r.paintCmds = append(r.paintCmds, g.commands...)
		r.paintCmds = append(r.paintCmds, layout.Command{Op: "group-pop"})
		r.deferred = append(r.deferred, deferredPaint{start: start, end: len(r.paintCmds), at: at})
		kept = append(kept, g)
		m.active = true
	}
	clear(m.ghosts[len(kept):])
	m.ghosts = kept
	r.insertRuns(out, len(r.paintCmds))
}

// index adds an element and all it holds to a map by id.
func index(all map[string]*element, e *element) {
	all[idKey(e.identity)] = e
	for _, child := range e.children {
		index(all, child)
	}
}

// rest is the end of a list of siblings: its first id, and how many there are. Lists
// that begin and end alike in one frame are the same.
type rest struct {
	first, last string
	n           int
}

// slotBefore returns the display index of the first of some siblings that is painted,
// or -1. The lists of siblings that went together end alike: each end is looked at once
// in a frame.
func (m *movers) slotBefore(ids []string) int {
	at, n := -1, 0
	for ; n < len(ids); n++ {
		if known, ok := m.slots[restOf(ids[n:])]; ok {
			at = known
			break
		}
		if sibling := m.built[ids[n]]; sibling != nil && sibling.paintFirst >= 0 {
			at = sibling.paintFirst
			break
		}
	}
	for k := range n {
		m.slots[restOf(ids[k:])] = at
	}
	return at
}

func restOf(ids []string) rest { return rest{ids[0], ids[len(ids)-1], len(ids)} }

// ghostSlot returns where in the display list the picture of g goes, or -1.
func (r *runtime) ghostSlot(g *mover, f *Frame, out *layout.Output) int {
	if g.heir != nil {
		if g.heir.seen != f.generation {
			return -1
		}
		return g.heir.e.paintFirst
	}
	parent := r.motion.built[g.parent]
	if parent == nil {
		return -1
	}
	n := r.motionIndex.find(out.Tree, g.parent)
	if n == nil {
		return -1
	}
	if g.inParent {
		origin := contentOrigin(n)
		g.shift = point{origin.x - g.origin.x, origin.y - g.origin.y}
	}
	if at := r.motion.slotBefore(g.before); at >= 0 {
		return at
	}
	return r.endOf(parent, len(out.Display))
}
