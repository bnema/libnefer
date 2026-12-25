package text

import (
	"encoding/binary"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"weak"

	"github.com/go-text/typesetting/font"
	"github.com/stretchr/testify/require"
)

const weightText = "Settings and headings AVAT"

func weightRequest(weight float32) Request {
	return Request{Families: []string{"Adwaita Sans"}, Size: 20, Weight: weight}
}

// ownAdvances checks that the glyphs of l were shaped by the instance of their
// run, which draws them, and returns it.
func ownAdvances(t *testing.T, l Layout, size float64) *Face {
	t.Helper()
	require.NotEmpty(t, l.Lines)
	for _, line := range l.Lines {
		for _, run := range line.Runs {
			unit := size / float64(run.Face.Shape.Upem())
			for _, g := range run.Glyphs {
				// Kerning moves some glyphs by up to a tenth of an em.
				require.InDelta(t, float64(run.Face.Shape.HorizontalAdvance(g.ID))*unit, g.Advance, size/10)
			}
		}
	}
	return l.Lines[0].Runs[0].Face
}

// Weights of one file measured in turn by one engine give what each gives alone.
func TestVariableTextWeights(t *testing.T) {
	c := fixture(t)
	e := NewEngine(c)
	last := 0.0
	for range 2 {
		for _, weight := range []float32{700, 400, 500, 900, 100} {
			alone, err := NewEngine(fixture(t)).Measure(weightText, weightRequest(weight), 0)
			require.NoError(t, err)
			l, err := e.Measure(weightText, weightRequest(weight), 0)
			require.NoError(t, err)
			require.Equal(t, alone.Width, l.Width, "weight %v", weight)
			ownAdvances(t, l, 20)
		}
		e.EndFrame()
	}
	for _, weight := range []float32{100, 400, 500, 700, 900} {
		l, err := e.Measure(weightText, weightRequest(weight), 0)
		require.NoError(t, err)
		require.Greater(t, l.Width, last, "weight %v", weight)
		last = l.Width
	}
	// The weight decides where lines break.
	thin, err := e.Measure(weightText, weightRequest(100), 0)
	require.NoError(t, err)
	for weight, lines := range map[float32]int{100: 1, 900: 2} {
		l, err := e.Measure(weightText, weightRequest(weight), thin.Width+1)
		require.NoError(t, err)
		require.Len(t, l.Lines, lines, "weight %v", weight)
	}
}

// Text and grids share one instance per weight, clamped to the axis, and all
// weights share the font file.
func TestVariableWeightInstances(t *testing.T) {
	data, err := os.ReadFile(filepath.Join(fixtureDir, "AdwaitaSans-Regular.ttf"))
	require.NoError(t, err)
	s := &countingSource{data: map[string][]byte{"roman": data, "italic": data}, reads: map[string]int{}}
	s.entries = []FontFile{
		{Path: "roman", Family: "Adwaita Sans", Aspect: font.Aspect{Weight: 400, Stretch: 1, Style: font.StyleNormal}},
		{Path: "italic", Family: "Adwaita Sans", Aspect: font.Aspect{Weight: 400, Stretch: 1, Style: font.StyleItalic}},
	}
	c, err := Load(s)
	require.NoError(t, err)
	e := NewEngine(c)
	face := func(weight float32, italic bool) *Face {
		r := weightRequest(weight)
		r.Italic = italic
		l, err := e.Measure("Hello", r, 0)
		require.NoError(t, err)
		return ownAdvances(t, l, 20)
	}
	for _, italic := range []bool{false, true} {
		cells := e.CellFont([]string{"Adwaita Sans"}, 500, 700)
		require.True(t, face(500, italic) == cells.Glyph('H', false, italic).Face)
		require.True(t, face(700, italic) == cells.Glyph('H', true, italic).Face)
	}
	require.NotEqual(t, face(500, false).ID, face(500, true).ID)
	require.False(t, face(500, false) == face(700, false))
	require.True(t, face(900, false) == face(1000, false), "over the axis")
	require.True(t, face(100, false) == face(1, false), "under the axis")
	require.Equal(t, map[string]int{"roman": 1, "italic": 1}, s.reads)
	for _, run := range []float32{500, 700} {
		key, err := GlyphKey(face(run, false), 40, 20, 0, face(run, false).Variations)
		require.NoError(t, err)
		require.Equal(t, VariationHash(face(run, false).Variations), key.Variations)
	}
	require.NotEqual(t, face(500, false).variationHash(), face(700, false).variationHash())
}

// A fallback face takes the weight too.
func TestVariableFallbackWeight(t *testing.T) {
	data := map[string][]byte{}
	for name, file := range map[string]string{"named": "NotoSansArabic-Regular.ttf", "other": "AdwaitaSans-Regular.ttf"} {
		b, err := os.ReadFile(filepath.Join(fixtureDir, file))
		require.NoError(t, err)
		data[name] = b
	}
	s := &countingSource{data: data, reads: map[string]int{}, entries: []FontFile{
		{Path: "named", Family: "Named", Aspect: font.Aspect{Weight: 400, Stretch: 1}},
		{Path: "other", Family: "Other", Aspect: font.Aspect{Weight: 400, Stretch: 1}},
	}}
	c, err := Load(s)
	require.NoError(t, err)
	e := NewEngine(c)
	widths := map[float32]float64{}
	for _, weight := range []float32{400, 700} {
		l, err := e.Measure("Hello", Request{Families: []string{"Named"}, Size: 20, Weight: weight}, 0)
		require.NoError(t, err)
		require.Equal(t, "Other", ownAdvances(t, l, 20).Family)
		widths[weight] = l.Width
	}
	require.Greater(t, widths[700], widths[400])
}

// The default instance of a font is only used for its own weight.
func TestVariableDefaultWeightIsNot400(t *testing.T) {
	data, err := os.ReadFile(filepath.Join(fixtureDir, "AdwaitaSans-Regular.ttf"))
	require.NoError(t, err)
	fvar := sfntTable(t, data, "fvar")
	axis := fvar[binary.BigEndian.Uint16(fvar[4:])+binary.BigEndian.Uint16(fvar[10:]):]
	require.Equal(t, "wght", string(axis[:4]))
	binary.BigEndian.PutUint32(axis[8:], 700<<16)
	c, err := Load(MemorySource{"patched.ttf": data})
	require.NoError(t, err)
	e := NewEngine(c)
	width := func(weight float32) float64 {
		l, err := e.Measure(weightText, weightRequest(weight), 0)
		require.NoError(t, err)
		ownAdvances(t, l, 20)
		return l.Width
	}
	require.Less(t, width(400), width(700))
	require.Equal(t, width(400), width(0), "the default of CSS is 400")
}

// What a style change replaces is freed, and a frame that repeats itself
// allocates nothing.
func TestVariableWeightsDoNotPileUp(t *testing.T) {
	e := NewEngine(fixture(t))
	var old []weak.Pointer[Face]
	for i := range 100 {
		e.Reset()
		weight := float32(110 + 7*i)
		l, err := e.Measure("Hello", weightRequest(weight), 0)
		require.NoError(t, err)
		old = append(old, weak.Make(ownAdvances(t, l, 20)))
		e.CellFont([]string{"Adwaita Sans"}, weight, 700).Glyph('H', true, false)
	}
	runtime.GC()
	alive := 0
	for _, p := range old {
		if p.Value() != nil {
			alive++
		}
	}
	require.LessOrEqual(t, alive, 2)
	r := weightRequest(700)
	frame := func() {
		if _, err := e.Measure("Hello", r, 0); err != nil {
			t.Fatal(err)
		}
		e.CellFont(r.Families, 803, 700).Glyph('H', true, false)
		e.EndFrame()
	}
	frame()
	if raceEnabled {
		return
	}
	require.Zero(t, testing.AllocsPerRun(50, frame))
}
