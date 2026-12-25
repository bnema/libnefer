package render

import (
	"image"
	"image/color"
	"slices"
	"testing"

	"bnema.dev/libnefer/gui/internal/css"
	"bnema.dev/libnefer/gui/internal/layout"
	"bnema.dev/libnefer/gui/internal/presentation/vkdevice"
	"bnema.dev/libnefer/gui/internal/text"
	"github.com/go-text/typesetting/font"
)

// The look changes how the text outside grids is blended and the shape of its
// letters, never where they are; the zero look changes nothing.
func TestTextLookOutsideGrids(t *testing.T) {
	cmd := glyphCommand(t, "Hx\u2192")
	cmd.Color = css.Color{R: 1, G: 1, B: 1, A: 1}
	for i, r := range "Hx\u2192" {
		n := 0
		for j := range cmd.Runs {
			for k := range cmd.Runs[j].Glyphs {
				if n == i {
					cmd.Runs[j].Glyphs[k].Hintable = text.Hintable(r)
				}
				n++
			}
		}
	}
	p, err := NewPreparer(1024, 4)
	if err != nil {
		t.Fatal(err)
	}
	draw := func(look layout.TextLook) []vkdevice.Instance {
		t.Helper()
		p.SetText(look)
		frame, err := p.Prepare([]layout.Command{cmd}, 1, 400, 100)
		if err != nil {
			t.Fatal(err)
		}
		instances, _ := ListInstances(frame)
		if len(instances) != 3 {
			t.Fatalf("%d glyphs", len(instances))
		}
		return slices.Clone(instances)
	}
	plain := draw(layout.TextLook{})
	for _, v := range plain {
		if v.Sides[0] != ([4]float32{}) {
			t.Errorf("zero look blends with %v", v.Sides[0])
		}
	}
	thick := draw(layout.TextLook{Thickness: 5, Backdrop: color.NRGBA{R: 255, A: 255}})
	for i, v := range thick {
		if v.Sides[0] != [4]float32{1, 0.2126, 2} {
			t.Errorf("glyph %d blends with %v", i, v.Sides[0])
		}
		if v.Sides[0] = plain[i].Sides[0]; v != plain[i] {
			t.Errorf("glyph %d moved", i)
		}
	}
	hinted := draw(layout.TextLook{Hint: true})
	for i, v := range hinted {
		if v.Bounds[0] != plain[i].Bounds[0] || v.Bounds[2] != plain[i].Bounds[2] {
			t.Errorf("glyph %d: columns %v, plain %v", i, v.Bounds, plain[i].Bounds)
		}
	}
	if hinted[0].Bounds == plain[0].Bounds || hinted[2].Bounds != plain[2].Bounds {
		t.Errorf("letters must be hinted and symbols not: %v, plain %v", hinted, plain)
	}
	if again := draw(layout.TextLook{}); !slices.Equal(again, plain) {
		t.Error("the zero look does not restore the text")
	}
	if p.Atlas.PagesUsed() != 1 {
		t.Errorf("%d atlas pages", p.Atlas.PagesUsed())
	}
}

// Cells keep whole pixels at any line height and box drawing fills them, so
// that rows join.
func TestCellLineHeight(t *testing.T) {
	f := cellFont(t)
	normal := f.Metrics(20)
	for _, tt := range []struct {
		line, scale float64
		want        int
	}{{40, 1.25, 50}, {21.3, 1.25, 27}, {8, 1.25, 10}, {0, 1.25, 1}, {float64(normal.Height) / 1.25, 1.25, normal.Height}} {
		p, err := NewPreparer(1024, 4)
		if err != nil {
			t.Fatal(err)
		}
		g := &layout.CellGrid{Cols: 1, Rows: 2, Cells: []layout.Cell{{Rune: 0x2502, Fg: cellWhite, Bg: cellRed}, {Rune: 0x2502, Fg: cellWhite, Bg: cellRed, Attrs: layout.CellUnderline | layout.CellStrikethrough}}}
		cmd := cellCommand(f, g)
		cmd[0].Rect.X, cmd[0].Rect.Y = 0, 0
		cmd[0].Cells.LineHeight, cmd[0].Cells.SetLineHeight = tt.line, true
		m := cmd[0].Cells.Metrics(tt.scale)
		if m.Height != tt.want || m.Width != normal.Width {
			t.Fatalf("line height %v: cells of %dx%d, want height %d", tt.line, m.Width, m.Height, tt.want)
		}
		if above, below := m.Above, tt.want-normal.Height-m.Above; below-above < 0 || below-above > 1 || m.Baseline != normal.Baseline+above {
			t.Errorf("line height %v: %d above and %d below, baseline %d", tt.line, above, below, m.Baseline)
		}
		frame, err := p.Prepare(cmd, tt.scale, 8000, 8000)
		if err != nil {
			t.Fatal(err)
		}
		instances, _ := ListInstances(frame)
		h := float32(tt.want)
		for _, v := range instances {
			y, height := v.Bounds[1], v.Bounds[3]
			switch full := height == h && (y == 0 || y == h); {
			case v.KindLayer[0] == 1 && !full, v.KindLayer[0] != 1 && !full && (y < h || y+height > 2*h):
				t.Errorf("line height %v: %v outside its cell", tt.line, v.Bounds)
			}
		}
		if len(instances) != 6 {
			t.Errorf("line height %v: %d quads", tt.line, len(instances))
		}
	}
	for r := rune(0x2500); r <= 0x259f; r++ { // no panic in cells of a pixel
		b := boxCanvas{img: image.NewAlpha(image.Rect(0, 0, 3, 1)), w: 3, h: 1, line: 2}
		b.draw(r)
	}
}

// Another shape of letters drops the old ones; another thickness keeps them.
func TestTextHintDropsGlyphs(t *testing.T) {
	cmd := glyphCommand(t, "H")
	cmd.Runs[0].Glyphs[0].Hintable = true
	p, err := NewPreparer(1024, 4)
	if err != nil {
		t.Fatal(err)
	}
	run := cmd.Runs[0]
	key, err := text.GlyphKey(run.Face, font.GID(run.Glyphs[0].ID), run.Size, run.Glyphs[0].X, run.Face.Variations)
	if err != nil {
		t.Fatal(err)
	}
	hinted := key
	hinted.Hint = true
	for _, tt := range []struct {
		look          layout.TextLook
		plain, hinted bool
	}{
		{layout.TextLook{}, true, false},
		{layout.TextLook{Thickness: 1}, true, false},
		{layout.TextLook{Thickness: 1, Hint: true}, false, true},
		{layout.TextLook{Hint: true}, false, true},
		{layout.TextLook{}, true, false},
	} {
		p.SetText(tt.look)
		if _, err := p.Prepare([]layout.Command{cmd}, 1, 400, 100); err != nil {
			t.Fatal(err)
		}
		_, plain := p.Atlas.Peek(key)
		if _, ok := p.Atlas.Peek(hinted); plain != tt.plain || ok != tt.hinted {
			t.Errorf("%+v: plain glyph kept %v, hinted %v", tt.look, plain, ok)
		}
	}
}

// Beside a grid in a full atlas, text takes room for its hinted glyphs only.
func TestHintedTextInFullAtlas(t *testing.T) {
	p, err := NewPreparer(64, 2)
	if err != nil {
		t.Fatal(err)
	}
	p.SetText(layout.TextLook{Hint: true})
	e := cjkEngine(t)
	grid := cellCommand(cellFont(t), &layout.CellGrid{Cols: 1, Rows: 1, Cells: make([]layout.Cell, 1)})[0]
	for _, s := range []string{"ABCD", "EFGH", "AEW"} {
		line, n := textCommand(t, e, s, 30)
		for i := range line.Runs[0].Glyphs {
			line.Runs[0].Glyphs[i].Hintable = true
		}
		preparedText(t, p, 1, n, 1, grid, line)
		for _, g := range line.Runs[0].Glyphs {
			key, err := text.GlyphKey(line.Runs[0].Face, font.GID(g.ID), 30, g.X, line.Runs[0].Face.Variations)
			if err != nil {
				t.Fatal(err)
			}
			if _, ok := p.Atlas.Peek(key); ok {
				t.Fatalf("%s: a glyph without hinting is in the atlas", s)
			}
		}
	}
	if p.Atlas.PagesUsed() != p.Atlas.MaxPages {
		t.Fatal("the atlas is not full")
	}
}
