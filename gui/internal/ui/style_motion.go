package ui

import (
	"bnema.dev/libnefer/gui/internal/css"
	"bnema.dev/libnefer/gui/motion"
)

// styleMotion is an element whose style has a transition.
type styleMotion struct {
	seen   uint64
	target css.Paint
	from   css.Paint // of each property, when it began to change
	part   [css.PaintProperties]motion.Value
}

// restyled is the style that an element is drawn with instead of its own.
type restyled struct {
	style    css.Style
	computed css.Computed
	shadows  []css.Shadow
}

// transition gives e the style that it has at this frame, between that of before
// and the one of the style sheet.
func (f *Frame) transition(e *element) {
	if e.computed == nil || f.owner == nil || f.owner.measuring {
		return
	}
	style := e.computed.Style
	paint, changed := style.Paint(), false
	// The colors of an ancestor that change are inherited on the way.
	if p := e.parent; p != nil && p.restyled {
		if now := p.computed.Style.Color; e.computed.ColorInherited && now != paint.Color {
			paint.Color, changed = now, true
		}
		if now := p.computed.Style.AccentColor; e.computed.AccentInherited && now != paint.Accent {
			paint.Accent, changed = now, true
		}
	}
	if len(style.Transitions) > 0 {
		changed = f.owner.motion.blend(f, e, &paint) || changed
	}
	if !changed {
		return
	}
	if e.look == nil {
		e.look = new(restyled)
	}
	e.restyled = true
	e.look.style = *style
	e.look.style.SetPaint(paint)
	e.look.computed = e.computed.Restyled(&e.look.style)
	e.computed = &e.look.computed
}

// blend sets the properties that are on their way in paint, which has those of the
// style sheet. It reports whether there are some.
func (m *movers) blend(f *Frame, e *element, paint *css.Paint) (changed bool) {
	id := idKey(e.identity)
	s := m.styles[id]
	if s == nil {
		if m.styles == nil {
			m.styles = make(map[string]*styleMotion)
		}
		s = &styleMotion{target: *paint}
		m.styles[id] = s
	}
	s.seen = f.generation
	target := *paint
	for p := range css.PaintProperties {
		v := &s.part[p]
		if !s.target.Same(&target, p) {
			now := s.target
			if v.Moving(m.clock) {
				now.Mix(&s.from, &s.target, p, v.At(m.clock), nil)
			}
			s.from.Mix(&now, &now, p, 0, nil)
			v.Set(0)
			v.To(1, m.timing(e.computed.Style.Of(p)), m.clock)
		}
		if v.Moving(m.clock) {
			var shadows []css.Shadow
			if p == css.PaintShadows && e.look != nil {
				shadows = e.look.shadows
			}
			paint.Mix(&s.from, &target, p, v.At(m.clock), shadows)
			if p == css.PaintShadows && e.look != nil {
				e.look.shadows = paint.Shadows
			}
			changed = true
		}
	}
	s.target = target
	if changed {
		f.animating = true
	}
	return changed
}

// dropStyles forgets the elements that the frame does not have.
func (m *movers) dropStyles(generation uint64) {
	for id, s := range m.styles {
		if s.seen != generation {
			delete(m.styles, id)
		}
	}
}
