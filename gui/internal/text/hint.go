package text

import (
	"cmp"
	"math"
	"slices"
	"unicode"

	"golang.org/x/image/font/sfnt"
	"golang.org/x/image/math/fixed"
)

// Hintable reports whether Key.Hint suits r: letters, digits and punctuation of
// the scripts that share the x-height and cap height of Latin. Symbols, icons
// and other scripts have other proportions.
func Hintable(r rune) bool {
	return r > ' ' && r < 0x7f || r >= 0x2010 && r <= 0x2027 || unicode.In(r, unicode.Latin, unicode.Greek, unicode.Cyrillic)
}

// zone is a height, in ems above the baseline, where letters end: flat ones
// like x and round ones like o, which go a little past it.
type zone struct{ flat, round float64 }

// hintZones are the zones of a face. ok is false when it lacks the letters.
type hintZones struct {
	base, x, capital, ascender, descender zone
	stem                                  float64 // thickness of the bar of T, 0 when unknown
	ascent                                float64 // of the line, as cells have it
	ok                                    bool
}

// hintZones measures the letters of a face that is rasterReady, once.
func (f *Face) hintZones() *hintZones {
	if f.zones != nil {
		return f.zones
	}
	f.zones = &hintZones{}
	const size = 1024
	var buf sfnt.Buffer
	var segments []outlineSegment
	ok := true
	measure := func(r rune) (low, high float64) {
		id, found := f.glyphIndex(&buf, r)
		if found {
			var err error
			segments, err = outline(f, id, fixed.I(size))
			found = err == nil && len(segments) > 0
		}
		if !found {
			ok = false
			return 0, 0
		}
		low, high = math.Inf(1), math.Inf(-1)
		for _, s := range segments {
			for _, p := range s.points[:s.count()] {
				low, high = min(low, -p.y/size), max(high, -p.y/size)
			}
		}
		return low, high
	}
	var z hintZones
	// z and T are flat in italics too, where x and p can have curved ends.
	_, z.x.flat = measure('z')
	z.base.round, z.x.round = measure('o')
	z.base.flat, z.capital.flat = measure('H')
	_, z.capital.round = measure('O')
	_, z.ascender.flat = measure('h')
	_, z.ascender.round = measure('i')
	z.descender.flat, _ = measure('p')
	z.descender.round, _ = measure('g')
	measure('T')
	z.stem = barOf(segments, size)
	_, z.ascent, _, _ = f.lineMetrics(&buf, 1)
	z.ok = ok && z.x.flat > 0 && z.x.round > 0 && math.Abs(z.base.flat) < 0.01
	*f.zones = z
	return f.zones
}

// barOf is the thickness in ems of the stroke at the top of an outline of size
// pixels, 0 when what is there is too thick for one.
func barOf(segments []outlineSegment, size float64) float64 {
	top, bottom := topOf(segments)/size, 0.0
	for i := range segments {
		for _, p := range segments[i].points[:segments[i].count()] {
			if y := -p.y / size; y < top-0.006 {
				bottom = max(bottom, y)
			}
		}
	}
	if top-bottom > 0.3 {
		return 0
	}
	return top - bottom
}

// heights is a piecewise linear map of heights above the baseline in pixels,
// increasing or flat. Outside its knots it has the slope of scale.
type heights struct {
	from, to [16]float64
	n        int
	scale    float64
}

func (h *heights) add(from, to float64) {
	// Skip zones that a face has in another order.
	if h.n > 0 && (from <= h.from[h.n-1] || to < h.to[h.n-1]) {
		return
	}
	h.from[h.n], h.to[h.n] = from, to
	h.n++
}

func (h *heights) at(y float64) float64 {
	if h.n == 0 {
		return y
	}
	i := 0
	for i < h.n && h.from[i] < y {
		i++
	}
	switch i {
	case 0:
		return h.to[0] + (y-h.from[0])*h.scale
	case h.n:
		return h.to[i-1] + (y-h.from[i-1])*h.scale
	}
	return h.to[i-1] + (y-h.from[i-1])*(h.to[i]-h.to[i-1])/(h.from[i]-h.from[i-1])
}

// heights returns the map that puts the zones on whole pixels at a size in
// pixels. All heights first grow or shrink with the x-height, whose rounding
// favors the larger size: rounding each zone alone would change the proportions
// of small text. Round letters then end like flat ones, or whole pixels past them
// in large text, and strokes at the zones are at least one pixel thick.
func (z *hintZones) heights(size float64) (h heights) {
	fit := math.Floor(z.x.round*size + 0.625)
	if !z.ok || fit < 3 {
		return h
	}
	h.scale = fit / (z.x.round * size)
	size *= h.scale
	grow := z.stem > 0 && z.stem*size < 1
	add := func(em, to float64) { h.add(em*size/h.scale, to) }
	// Overshoots become whole pixels too, most often none.
	bottom := func(v zone) {
		flat := math.Round(v.flat * size)
		add(v.round, flat+math.Round((v.round-v.flat)*size))
		add(v.flat, flat)
	}
	top := func(v zone) {
		flat := math.Round(v.flat * size)
		if grow {
			add(v.flat-z.stem, flat-1)
		}
		add(v.flat, flat)
		add(v.round, flat+math.Round((v.round-v.flat)*size))
	}
	bottom(z.descender)
	bottom(zone{0, z.base.round})
	if grow {
		add(z.stem, 1)
	}
	top(z.x)
	top(z.capital)
	top(z.ascender)
	return h
}

// keepTop squeezes what a hinted glyph has above the capitals, such as an accent,
// so that it ends in the line of its face when it did without hinting, whose
// top was plain, and no further out otherwise.
func (z *hintZones) keepTop(segments []outlineSegment, h *heights, size, plain float64) {
	limit := max(math.Ceil(plain), math.Round(z.ascent*size))
	from, high := h.at(z.capital.round*size), topOf(segments)
	if high <= limit || limit <= from {
		return
	}
	for i := range segments {
		for j := range segments[i].points {
			if p := &segments[i].points[j]; -p.y > from {
				p.y = -(from + (-p.y-from)*(limit-from)/(high-from))
			}
		}
	}
}

// topOf is the height of the highest point of segments.
func topOf(segments []outlineSegment) float64 {
	top := math.Inf(-1)
	for i := range segments {
		for _, p := range segments[i].points[:segments[i].count()] {
			top = max(top, -p.y)
		}
	}
	return top
}

// alignBars moves the horizontal strokes of a glyph between its zones, such as
// the bars of e and =, so that one edge of each lies between two pixels. Strokes
// keep their thickness and the parts between them stretch.
func alignBars(segments []outlineSegment, size float64) {
	type edge struct{ y, dx float64 }
	var buf [16]edge
	edges := buf[:0]
	var at, start point
	area, low, high := 0.0, math.Inf(1), math.Inf(-1)
	line := func(to point) {
		area += at.x*to.y - to.x*at.y
		if dx := to.x - at.x; math.Abs(to.y-at.y) < 0.02 && math.Abs(dx) > size/8 && len(edges) < cap(edges) {
			edges = append(edges, edge{-at.y, dx})
		}
		at = to
	}
	for i := range segments {
		s := &segments[i]
		for _, p := range s.points[:s.count()] {
			low, high = min(low, -p.y), max(high, -p.y)
		}
		end := s.points[s.count()-1]
		switch s.op {
		case 0:
			line(start)
			at, start = end, end
		case 1:
			line(end)
		default:
			area += at.x*end.y - end.x*at.y
			at = end
		}
	}
	line(start)
	slices.SortFunc(edges, func(a, b edge) int { return cmp.Compare(a.y, b.y) })
	h := heights{scale: 1}
	for i := 1; i < len(edges) && h.n < len(h.from)-3; i++ {
		// The outline is filled on one side: its direction tells the bottom of
		// a stroke from the bottom of a gap.
		bottom, top := edges[i-1], edges[i]
		if (bottom.dx < 0) != (area > 0) || (top.dx < 0) == (area > 0) || top.y-bottom.y > size/5 {
			continue
		}
		up, down := math.Round(top.y)-top.y, math.Round(bottom.y)-bottom.y
		move := up
		if math.Abs(down) < math.Abs(up) {
			move = down
		}
		if h.n == 0 && low < bottom.y-0.02 {
			h.add(low, low)
		}
		h.add(bottom.y, bottom.y+move)
		h.add(top.y, top.y+move)
	}
	if h.n == 0 {
		return
	}
	if high > h.from[h.n-1]+0.02 {
		h.add(high, high)
	}
	for i := range segments {
		for j := range segments[i].points {
			p := &segments[i].points[j]
			p.y = -h.at(-p.y)
		}
	}
}
