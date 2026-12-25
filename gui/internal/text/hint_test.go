package text

import (
	"bytes"
	"math"
	"testing"

	"github.com/go-text/typesetting/font"
	"golang.org/x/image/font/sfnt"
)

// hintFaces are a static and a variable face.
func hintFaces(t *testing.T) map[string]*Face {
	t.Helper()
	catalog, err := Load(DirectorySource(fixtureDir))
	if err != nil {
		t.Fatal(err)
	}
	faces := make(map[string]*Face)
	for _, family := range []string{"Noto Sans", "Adwaita Sans"} {
		g := NewEngine(catalog).CellFont([]string{family}, 400, 700).Glyph('x', false, false)
		if g.Face == nil || g.Face.Family != family {
			t.Fatalf("no face for %s: %+v", family, g.Face)
		}
		faces[family] = g.Face
	}
	return faces
}

func TestHintHeights(t *testing.T) {
	whole := func(v float64) bool { return math.Abs(v-math.Round(v)) < 1e-9 }
	for name, face := range hintFaces(t) {
		z := face.hintZones()
		if !z.ok {
			t.Fatalf("%s: zones %+v", name, z)
		}
		for size := 6.0; size < 80; size += 0.37 {
			h := z.heights(size)
			if got := h.at(0); got != 0 {
				t.Fatalf("%s %v: baseline at %v", name, size, got)
			}
			for what, em := range map[string]float64{"x": z.x.flat, "o": z.x.round, "H": z.capital.flat, "O": z.capital.round, "bottom of o": z.base.round, "p": z.descender.flat} {
				if got := h.at(em * size); !whole(got) || math.Abs(got-em*size) > 1.6 {
					t.Fatalf("%s %v: %s from %v to %v", name, size, what, em*size, got)
				}
			}
			if x, o := h.at(z.x.flat*size), h.at(z.x.round*size); (z.x.round-z.x.flat)*size < 0.4 && math.Abs(x-o) > 1e-9 {
				t.Fatalf("%s %v: o ends at %v, x at %v", name, size, o, x)
			}
			if stem := h.at(z.x.flat*size) - h.at((z.x.flat-z.stem)*size); stem < 0.8 {
				t.Fatalf("%s %v: stroke of %v pixels", name, size, stem)
			}
			last := math.Inf(-1)
			for y := -size; y < 2*size; y += size / 500 {
				if got := h.at(y); got < last-1e-9 {
					t.Fatalf("%s %v: height %v goes down from %v to %v", name, size, y, last, got)
				} else {
					last = got
				}
			}
		}
	}
	var none heights
	if got := none.at(3.3); got != 3.3 {
		t.Errorf("no zones: %v", got)
	}
}

// Hinted letters fill their top and bottom rows, under a key of their own, with
// the same columns.
func TestHintRaster(t *testing.T) {
	for name, face := range hintFaces(t) {
		var buf sfnt.Buffer
		id, _ := face.glyphIndex(&buf, 'H')
		plainKey, err := GlyphKey(face, id, 18.667, 0, face.Variations)
		if err != nil {
			t.Fatal(err)
		}
		key := plainKey
		key.Hint = true
		if key == plainKey {
			t.Fatal("hinted and plain glyphs share a key")
		}
		plain, err := Rasterize(face, plainKey)
		if err != nil {
			t.Fatal(err)
		}
		mask, err := Rasterize(face, key)
		if err != nil {
			t.Fatal(err)
		}
		row := func(m Mask, y int) (ink int) {
			for _, a := range m.Alpha.Pix[y*m.Alpha.Stride:][:m.Alpha.Rect.Dx()] {
				ink += int(a)
			}
			return ink
		}
		same := func(a, b int) bool { return max(a-b, b-a) <= a/50 }
		// One row of padding surrounds the letter.
		h := mask.Alpha.Rect.Dy()
		if top, second, bottom := row(mask, 1), row(mask, 2), row(mask, h-2); !same(second, top) || !same(second, bottom) || top == 0 {
			t.Errorf("%s: rows of H: %d %d ... %d", name, top, second, bottom)
		}
		if same(row(plain, 2), row(plain, 1)) {
			t.Errorf("%s: plain H is already sharp: the test shows nothing", name)
		}
		if mask.Alpha.Rect.Dx() != plain.Alpha.Rect.Dx() || mask.Origin.X != plain.Origin.X {
			t.Errorf("%s: columns %v at %v, plain %v at %v", name, mask.Alpha.Rect, mask.Origin, plain.Alpha.Rect, plain.Origin)
		}
	}
}

func TestHintable(t *testing.T) {
	for _, r := range "aZ09.,{|=é–…Жλ" {
		if !Hintable(r) {
			t.Errorf("%q is not hintable", r)
		}
	}
	for _, r := range []rune{0, ' ', 0xb1, '→', '─', '█', '✓', '⠿', '漢', 0xe0b0, 0xf0a1e, 0x1f600} {
		if Hintable(r) {
			t.Errorf("%q is hintable", r)
		}
	}
}

// A face without Latin letters has no zones: its glyphs stay as they are.
func TestHintWithoutLetters(t *testing.T) {
	face := *hintFaces(t)["Noto Sans"]
	face.zones = &hintZones{}
	key, err := GlyphKey(&face, font.GID(40), 18.667, 0, face.Variations)
	if err != nil {
		t.Fatal(err)
	}
	plain, err := Rasterize(&face, key)
	if err != nil {
		t.Fatal(err)
	}
	key.Hint = true
	hinted, err := Rasterize(&face, key)
	if err != nil || !bytes.Equal(plain.Alpha.Pix, hinted.Alpha.Pix) {
		t.Errorf("glyph changed (%v)", err)
	}
}

// The bars of e and = have a sharp edge at any size, and the glyph keeps its
// height.
func TestHintBars(t *testing.T) {
	for name, face := range hintFaces(t) {
		var buf sfnt.Buffer
		for _, r := range "e=+-HEAt" {
			id, _ := face.glyphIndex(&buf, r)
			for size := 10.0; size < 40; size += 0.7 {
				key, err := GlyphKey(face, id, size, 0, face.Variations)
				if err != nil {
					t.Fatal(err)
				}
				segments, err := outline(face, id, key.Size)
				if err != nil {
					t.Fatal(err)
				}
				h := face.hintZones().heights(float64(key.Size) / 64)
				bounds := func() (low, high float64) {
					low, high = math.Inf(1), math.Inf(-1)
					for i := range segments {
						for _, p := range segments[i].points[:segments[i].count()] {
							low, high = min(low, p.y), max(high, p.y)
						}
					}
					return low, high
				}
				for i := range segments {
					for j := range segments[i].points {
						segments[i].points[j].y = -h.at(-segments[i].points[j].y)
					}
				}
				low, high := bounds()
				alignBars(segments, size)
				newLow, newHigh := bounds()
				if limit := 0.51; math.Abs(newLow-low) > limit || math.Abs(newHigh-high) > limit || r != '=' && r != '-' && r != '+' && math.Abs(newLow-low)+math.Abs(newHigh-high) > 0.02 {
					t.Fatalf("%s %c at %v: from %v..%v to %v..%v", name, r, size, low, high, newLow, newHigh)
				}
				sharp := 0
				var at point
				for i := range segments {
					s := &segments[i]
					end := s.points[s.count()-1]
					if s.op == 1 && math.Abs(end.y-at.y) < 0.02 && math.Abs(end.x-at.x) > size/8 && math.Abs(end.y-math.Round(end.y)) < 0.03 {
						sharp++
					}
					at = end
				}
				want := 1
				if r == '=' {
					want = 2
				}
				if sharp < want {
					t.Fatalf("%s %c at %v: %d sharp edges", name, r, size, sharp)
				}
			}
		}
	}
}

// The bar of T gives the thickness of thin strokes, which hinting makes one
// pixel; what cannot be a stroke is ignored.
func TestHintThinStrokes(t *testing.T) {
	face := hintFaces(t)["Adwaita Sans"]
	last := 0.0
	for _, weight := range []float32{100, 200, 400, 900} {
		thin := face.WithVariations([]font.Variation{{Tag: wght, Value: weight}})
		z := thin.hintZones()
		if z.stem <= last || z.stem > 0.2 {
			t.Fatalf("weight %v: stroke of %v em after %v", weight, z.stem, last)
		}
		last = z.stem
	}
	z := face.WithVariations([]font.Variation{{Tag: wght, Value: 100}}).hintZones()
	h := z.heights(20)
	if got := h.at(z.capital.flat*20) - h.at((z.capital.flat-z.stem)*20); math.Abs(got-1) > 1e-6 {
		t.Errorf("thin stroke of %v pixels", got)
	}
	unknown := *z
	unknown.stem = 0
	thick := *z
	thick.stem = 0.2
	if h := unknown.heights(20); h != thick.heights(20) {
		t.Errorf("a face without a known stroke is stretched: %+v", h)
	}
}

// Hinting pushes no accent out of the cell of its face, nor further out.
func TestHintKeepsAccentsInCell(t *testing.T) {
	for name, face := range hintFaces(t) {
		var buf sfnt.Buffer
		for _, r := range "ÉÅÊÖŇÑŽ" {
			id, ok := face.glyphIndex(&buf, r)
			if !ok {
				t.Fatalf("%s lacks %c", name, r)
			}
			for size := 10.0; size <= 40; size++ {
				key, err := GlyphKey(face, id, size, 0, face.Variations)
				if err != nil {
					t.Fatal(err)
				}
				plain, err := Rasterize(face, key)
				if err != nil {
					t.Fatal(err)
				}
				key.Hint = true
				hinted, err := Rasterize(face, key)
				if err != nil {
					t.Fatal(err)
				}
				_, ascent, _, _ := face.lineMetrics(&buf, size)
				if hinted.Origin.Y+1 < min(plain.Origin.Y+1, -int(math.Round(ascent))) {
					t.Errorf("%s %c at %v: top at %d, %d without hinting", name, r, size, hinted.Origin.Y+1, plain.Origin.Y+1)
				}
			}
		}
	}
}

func TestHintStrokeThickness(t *testing.T) {
	// An outline from the baseline to 700, with a point at each height.
	outline := func(heights ...float64) (segments []outlineSegment) {
		for i, y := range append([]float64{0, 700}, heights...) {
			segments = append(segments, outlineSegment{op: min(i, 1), points: [3]point{{float64(i), -y}}})
		}
		return segments
	}
	for _, tt := range []struct {
		segments []outlineSegment
		want     float64
	}{
		{outline(690), 0.01},
		{outline(697, 600), 0.1}, // uneven top
		{outline(400), 0.3},
		{outline(), 0}, // no bar
	} {
		if got := barOf(tt.segments, 1000); math.Abs(got-tt.want) > 1e-9 {
			t.Errorf("%v: %v, want %v", tt.segments, got, tt.want)
		}
	}
}
