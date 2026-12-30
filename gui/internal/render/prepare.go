// Package render prepares ordered physical-pixel primitives for Vulkan submission.
// It does not own the display list or its borrowed font faces.
package render

import (
	"errors"
	"fmt"
	"image"
	"math"
	"slices"

	"bnema.dev/libnefer/gui/internal/css"
	"bnema.dev/libnefer/gui/internal/layout"
	"bnema.dev/libnefer/gui/internal/presentation/vkdevice"
	"bnema.dev/libnefer/gui/internal/text"
	"bnema.dev/libnefer/gui/motion"
	"github.com/go-text/typesetting/font"
)

// Quad is a physical-pixel rectangle with a physical clip. Color is straight
// sRGB; conversion to premultiplied linear color belongs at the GPU boundary.
// Glyphs refer to an atlas placement valid only for this prepared frame.
type Quad struct {
	Op     string
	Rect   layout.Rect
	Clip   layout.Rect
	Color  css.Color
	Radii  [4]float64
	Widths layout.Edges
	Colors css.ColorSides
	Glyph  text.Placement
	Image  image.Image
	// Shape is the original box when the draw bounds extend past it.
	Shape layout.Rect
	// Shadow holds physical offset, blur and spread. Inset is carried separately.
	Shadow [4]float64
	Inset  bool
	// Cells holds the ready instances of a "cells" quad, which uses no other
	// field but Rect and Clip, their bounds.
	Cells *[]vkdevice.Instance
	// From is the part of the window that a group is drawn in, before its look
	// moves it to Rect.
	From layout.Rect
}

type Frame struct {
	Quads   []Quad
	Uploads []text.Upload
}

// Preparer owns the glyph atlas and the obligation to deliver its changes to the
// GPU mirror. Prepare hands the caller every change not yet known to be
// submitted; Submitted is the only acknowledgement. A frame that is retried,
// abandoned, superseded or never reached submission therefore never loses
// atlas changes: the next Prepare resends whole pages (placements are kept).
type Preparer struct {
	Atlas *text.Atlas
	text  layout.TextLook // of text outside cell grids
	// overflow is set while a frame is prepared again with an empty atlas.
	overflow bool
	// owed is true while the latest issued uploads have not been submitted.
	owed   bool
	issued []text.Upload
	grids  map[cellKey]*cellCache
	frame  uint64 // counts PrepareInto calls
	// cellPages are the atlas pages the grids of this frame use. They are
	// limited to all but one, which stays for text; a single page is shared,
	// grids getting what text leaves of it.
	cellPages uint64
	// cellFull is set once the atlas refused a character in this frame: no
	// other one is rasterized until the next.
	cellFull bool
	// cellRasters counts the characters grids rasterized.
	cellRasters int
}

// NewPreparer bounds the grayscale glyph atlas. Call Prepare synchronously with
// layout; the atlas and shaped faces are not safe for concurrent use.
func NewPreparer(size, pages int) (*Preparer, error) {
	a, err := text.NewAtlas(size, pages)
	if err != nil {
		return nil, err
	}
	return &Preparer{Atlas: a}, nil
}

func intersect(a, b layout.Rect) layout.Rect {
	x, y := math.Max(a.X, b.X), math.Max(a.Y, b.Y)
	return layout.Rect{X: x, Y: y, W: math.Max(0, math.Min(a.X+a.W, b.X+b.W)-x), H: math.Max(0, math.Min(a.Y+a.H, b.Y+b.H)-y)}
}

func physical(r layout.Rect, scale float64) layout.Rect {
	x, y, w, h := layout.Physical(r, scale)
	return layout.Rect{X: float64(x), Y: float64(y), W: float64(w), H: float64(h)}
}

func scaled(e layout.Edges, scale float64) layout.Edges {
	return layout.Edges{Top: e.Top * scale, Right: e.Right * scale, Bottom: e.Bottom * scale, Left: e.Left * scale}
}

// maxQuadPrealloc bounds speculative storage for mostly clipped documents.
// Visible frames larger than this grow normally as their quads are emitted.
const maxQuadPrealloc = 512

// glyphReach bounds, in ems, how far a glyph's ink extends from its pen
// position (stacked marks, swashes, italic overhang); glyphs farther than
// this outside the clip are skipped before rasterizing.
const glyphReach = 4

// quadCapacity estimates one quad per glyph and drawable command, capped so
// offscreen content cannot force a large allocation before culling.
func quadCapacity(commands []layout.Command) int {
	n := 0
	for i := range commands {
		switch cmd := &commands[i]; cmd.Op {
		case "clip-push", "clip-pop":
		case "text", "preedit-text":
			for j := range cmd.Runs {
				n += len(cmd.Runs[j].Glyphs)
			}
		default:
			n++
		}
	}
	return min(n, maxQuadPrealloc)
}

// inReach reports whether the ink of a glyph may show in clip. It stays within
// reach of its pen position: testing that before the atlas lookup makes clipped
// text, like the hidden rows of a long scrolled menu, cost a few compares per
// glyph.
func inReach(x, y, reach, advance float64, clip layout.Rect) bool {
	return !(y+reach <= clip.Y || y-reach >= clip.Y+clip.H || x+reach+advance <= clip.X || x-reach >= clip.X+clip.W)
}

// drawable returns mask, or an empty one, which the atlas remembers, when the
// glyph has no usable outline or is larger than a page: a font or a size must not
// make a whole frame fail.
func (p *Preparer) drawable(mask text.Mask, err error) text.Mask {
	if err != nil || p.tooLarge(mask.Alpha.Rect.Dx(), mask.Alpha.Rect.Dy()) {
		return text.Mask{Alpha: image.NewAlpha(image.Rectangle{})}
	}
	return mask
}

// tooLarge reports whether a page has no room for a mask with its padding.
func (p *Preparer) tooLarge(w, h int) bool { return max(w, h)+2 > p.Atlas.Size }

// textGlyph returns the atlas placement of a glyph of ordinary text. In a frame
// that overflows an empty atlas, glyphs without room are left out.
func (p *Preparer) textGlyph(face *text.Face, key text.Key) (text.Placement, error) {
	if place, ok := p.Atlas.Lookup(key); ok {
		return place, nil
	}
	place, err := p.Atlas.Insert(key, p.drawable(text.Rasterize(face, key)))
	if p.overflow && errors.Is(err, text.ErrAtlasFull) {
		return text.Placement{Page: -1}, nil
	}
	return place, err
}

// reserveText puts every visible text glyph of commands in the atlas and marks
// its page as used. Invalid commands are left for PrepareInto to report.
func (p *Preparer) reserveText(commands []layout.Command, scale float64, clip layout.Rect) error {
	var stackBuf [8]layout.Rect
	stack, window := stackBuf[:0], clip
	for _, cmd := range commands {
		switch cmd.Op {
		case "clip-push":
			stack = append(stack, clip)
			clip = intersect(clip, physical(cmd.Rect, scale))
		case "group-push":
			stack = append(stack, clip)
			if cmd.Group != nil && cmd.Group.Look != motion.Still {
				clip = window
			}
		case "clip-pop", "group-pop":
			if len(stack) > 0 {
				clip, stack = stack[len(stack)-1], stack[:len(stack)-1]
			}
		case "text", "preedit-text":
			for _, run := range cmd.Runs {
				if run.Face == nil || run.FaceID != run.Face.ID || run.Size <= 0 || run.Size*scale > text.MaxSize {
					continue
				}
				reach := glyphReach * run.Size * scale
				for _, glyph := range run.Glyphs {
					x, y := glyph.X*scale, glyph.Y*scale
					if !inReach(x, y, reach, glyph.Advance*scale, clip) {
						continue
					}
					key, err := text.GlyphKey(run.Face, font.GID(glyph.ID), run.Size*scale, x, run.Face.Variations)
					if err != nil {
						return err
					}
					key.Hint = p.text.Hint && glyph.Hintable
					if _, err := p.textGlyph(run.Face, key); err != nil {
						return err
					}
				}
			}
		}
	}
	return nil
}

// SetText changes the look of text outside cell grids. Glyphs of another shape
// leave the atlas.
func (p *Preparer) SetText(look layout.TextLook) {
	if look.Hint != p.text.Hint {
		p.Atlas.Clear()
	}
	p.text = clampLook(look)
}

func clampLook(look layout.TextLook) layout.TextLook {
	if look.Thickness = min(look.Thickness, 2); !(look.Thickness > 0) {
		look.Thickness = 0
	}
	return look
}

// blend is cellPlace.blend for text outside grids, carried in Quad.Colors.
func (p *Preparer) blend(c css.Color) (sides css.ColorSides) {
	if p.text.Thickness > 0 {
		fg := 0.2126*toLinear(c.R) + 0.7152*toLinear(c.G) + 0.0722*toLinear(c.B)
		sides.Top = css.Color{R: fg, G: float64(luminance(p.text.Backdrop)), B: p.text.Thickness}
	}
	return sides
}

// Prepare converts logical rectangles once, using layout.Physical as the sole
// logical-to-physical edge-rounding boundary. A clip-push intersects its parent
// clip; rounded clips intentionally use only their axis-aligned bounds in V1.
// Clip-pop without a push and unknown operations are rejected, not dropped.
// Image commands without a source are rejected. Failed frames do not produce
// partial output.
func (p *Preparer) Prepare(commands []layout.Command, scale float64, width, height int) (Frame, error) {
	// Frames are returned detached and may outlive later Prepare calls, so
	// the backing array is never reused. Cell grids are the exception: their
	// quads alias p's cache.
	return p.PrepareInto(nil, commands, scale, width, height)
}

// PrepareInto is Prepare reusing quads' backing array for the returned frame's
// Quads. The frame aliases quads, so it is valid only until quads is reused:
// callers that keep frames must use Prepare. Pass the last frame's Quads
// unchanged: its length tells how much of a past peak buffer is still needed.
func (p *Preparer) PrepareInto(quads []Quad, commands []layout.Command, scale float64, width, height int) (Frame, error) {
	frame, err := p.prepare(quads, commands, scale, width, height)
	if errors.Is(err, text.ErrAtlasFull) {
		// Glyphs cached over every page can leave no room for new ones, for
		// example after a grid filled the atlas: start the frame over with an
		// empty one. Its pages still exist, so text takes its room before any
		// grid does. Text that does not fit by itself loses some glyphs.
		p.Atlas.Clear()
		p.overflow = true
		frame, err = p.prepare(quads, commands, scale, width, height)
		p.overflow = false
	}
	return frame, err
}

func (p *Preparer) prepare(quads []Quad, commands []layout.Command, scale float64, width, height int) (Frame, error) {
	if p == nil || p.Atlas == nil || scale <= 0 || math.IsNaN(scale) || math.IsInf(scale, 0) || width <= 0 || height <= 0 {
		return Frame{}, fmt.Errorf("render: invalid frame dimensions, scale, or atlas")
	}
	p.Atlas.BeginFrame()
	p.frame++
	p.cellPages, p.cellFull = 0, false
	defer p.dropGrids()
	// Bound the initial reservation; larger visible frames grow through
	// append after culling.
	n := quadCapacity(commands)
	if cap(quads) > bufferSlack*max(n, len(quads))+64 {
		quads = nil // do not pin a past peak frame's buffer
	}
	clear(quads[:cap(quads)]) // drop image and glyph references from the last frame
	if cap(quads) < n {
		quads = make([]Quad, 0, n)
	}
	frame := Frame{Quads: quads[:0]}
	clip := layout.Rect{W: float64(width), H: float64(height)}
	var stackBuf [8]layout.Rect // nested clips beyond this depth grow on the heap
	stack, window := stackBuf[:0], clip
	var groupBuf [4]openGroup
	groups := groupBuf[:0]
	// Once every page exists a grid may evict glyphs that text is about to
	// use: text then takes its room before any grid does.
	full := p.Atlas.PagesUsed() == p.Atlas.MaxPages
	if full && slices.ContainsFunc(commands, func(c layout.Command) bool { return c.Op == "cells" }) {
		if err := p.reserveText(commands, scale, clip); err != nil {
			return Frame{}, err
		}
	}
	for _, cmd := range commands {
		switch cmd.Op {
		case "clip-push":
			stack = append(stack, clip)
			clip = intersect(clip, physical(cmd.Rect, scale))
			continue
		case "clip-pop":
			if len(stack) == 0 {
				return Frame{}, fmt.Errorf("render: unbalanced clip-pop")
			}
			clip = stack[len(stack)-1]
			stack = stack[:len(stack)-1]
			continue
		case "group-push":
			if cmd.Group == nil {
				return Frame{}, fmt.Errorf("render: group %q has no look", cmd.ID)
			}
			g := openGroup{group: cmd.Group, first: len(frame.Quads), clip: clip, clips: len(stack)}
			if !g.still() {
				// The clip is for the place that the look gives it.
				clip = window
				frame.Quads = append(frame.Quads, Quad{Op: "group-push"})
			}
			groups = append(groups, g)
			continue
		case "group-pop":
			if len(groups) == 0 || groups[len(groups)-1].clips != len(stack) {
				return Frame{}, fmt.Errorf("render: unbalanced group-pop")
			}
			g := groups[len(groups)-1]
			groups, clip = groups[:len(groups)-1], g.clip
			frame.Quads = g.close(frame.Quads, window, scale)
			continue
		case "text", "preedit-text":
			blend := p.blend(cmd.Color)
			for _, run := range cmd.Runs {
				if run.Face == nil || run.FaceID != run.Face.ID || run.Size <= 0 {
					return Frame{}, fmt.Errorf("render: missing or mismatched face for %q", cmd.ID)
				}
				if run.Size*scale > text.MaxSize {
					continue
				}
				reach := glyphReach * run.Size * scale
				for _, glyph := range run.Glyphs {
					x, y := glyph.X*scale, glyph.Y*scale
					if !inReach(x, y, reach, glyph.Advance*scale, clip) {
						continue
					}
					key, err := text.GlyphKey(run.Face, font.GID(glyph.ID), run.Size*scale, x, run.Face.Variations)
					if err != nil {
						return Frame{}, err
					}
					key.Hint = p.text.Hint && glyph.Hintable
					// Looked up here: a call for each cached glyph costs
					// several percent of a text frame.
					place, ok := p.Atlas.Lookup(key)
					if !ok {
						if place, err = p.textGlyph(run.Face, key); err != nil {
							return Frame{}, err
						}
					}
					if place.Page < 0 || place.Rect.Empty() {
						continue
					}
					r := layout.Rect{X: float64(int(math.Floor(x)) + place.Origin.X), Y: float64(int(math.Floor(y)) + place.Origin.Y), W: float64(place.Rect.Dx()), H: float64(place.Rect.Dy())}
					if v := intersect(clip, r); v.W > 0 && v.H > 0 {
						frame.Quads = append(frame.Quads, Quad{Op: "glyph", Rect: r, Clip: clip, Color: opacity(cmd.Color, cmd.Opacity), Colors: blend, Glyph: place})
					}
				}
			}
			continue
		case "cells":
			var err error
			if frame.Quads, err = p.cells(frame.Quads, cmd.ID, cmd.Cells, cmd.Rect, cmd.Opacity, clip, scale); err != nil {
				return Frame{}, err
			}
			continue
		case "image":
			if cmd.Image == nil {
				return Frame{}, fmt.Errorf("render: image %q has no pixel source", cmd.ID)
			}
		case "rect", "border", "outline", "shadow", "selection", "caret", "preedit-underline", "preedit-caret":
		default:
			return Frame{}, fmt.Errorf("render: unknown display operation %q", cmd.Op)
		}
		if cmd.Op == "border" && !(cmd.Widths.Top > 0 || cmd.Widths.Right > 0 || cmd.Widths.Bottom > 0 || cmd.Widths.Left > 0) {
			// A border without a positive width (zero or NaN) paints only
			// antialiased corner traces where its outer and inner edges meet.
			continue
		}
		r := physical(cmd.Rect, scale)
		shape := r
		var shadow [4]float64
		inset := false
		if cmd.Op == "outline" {
			// Layout already applies outline-offset to Rect; width grows outward.
			w := cmd.Widths.Top * scale
			r = layout.Rect{X: r.X - w, Y: r.Y - w, W: r.W + 2*w, H: r.H + 2*w}
		}
		if cmd.Op == "shadow" {
			if cmd.Shadow == nil {
				return Frame{}, fmt.Errorf("render: shadow %q has no parameters", cmd.ID)
			}
			sh := cmd.Shadow
			shadow = [4]float64{sh.X.Value * scale, sh.Y.Value * scale, sh.Blur.Value * scale, sh.Spread.Value * scale}
			inset = sh.Inset
			if !inset {
				// Three standard deviations cover the visible Gaussian tail.
				pad := shadow[2]*1.5 + math.Max(0, shadow[3])
				r = layout.Rect{X: r.X + shadow[0] - pad, Y: r.Y + shadow[1] - pad, W: r.W + 2*pad, H: r.H + 2*pad}
			}
		}
		if v := intersect(clip, r); v.W == 0 || v.H == 0 {
			continue
		}
		color := cmd.Color
		if cmd.Op == "shadow" {
			color = cmd.Shadow.Color
		}
		q := Quad{Op: cmd.Op, Rect: r, Clip: clip, Color: opacity(color, cmd.Opacity), Widths: scaled(cmd.Widths, scale), Colors: cmd.Colors, Shape: shape, Shadow: shadow, Inset: inset, Image: cmd.Image}
		if cmd.Op == "image" {
			q.Color = css.Color{R: 1, G: 1, B: 1, A: opacity(css.Color{A: 1}, cmd.Opacity).A}
		}
		for i, v := range cmd.Radii {
			q.Radii[i] = v * scale
		}
		frame.Quads = append(frame.Quads, q)
	}
	if len(stack) > 0 {
		return Frame{}, fmt.Errorf("render: unbalanced clip-push")
	}
	if len(groups) > 0 {
		return Frame{}, fmt.Errorf("render: unbalanced group-push")
	}
	if p.owed {
		// The previous frame's uploads may never have reached the GPU. Full pages
		// subsume them and any changes made since.
		p.Atlas.MarkAllDirty()
	}
	frame.Uploads = p.Atlas.Uploads()
	p.issued, p.owed = frame.Uploads, len(frame.Uploads) > 0
	return frame, nil
}

// Submitted acknowledges that uploads, as returned in the most recent Prepare's
// Frame.Uploads, were recorded in a successfully submitted GPU submission.
// Any other slice (an older, superseded frame or foreign data) is ignored and
// the latest frame's uploads stay owed. Call it on the Prepare owner's loop.
func (p *Preparer) Submitted(uploads []text.Upload) {
	if p == nil || len(uploads) == 0 || len(uploads) != len(p.issued) || &uploads[0] != &p.issued[0] {
		return
	}
	p.owed, p.issued = false, nil
}

func opacity(c css.Color, a float64) css.Color {
	c.A *= math.Max(0, math.Min(1, a))
	return c
}
