package ui

import (
	"fmt"
	"image/color"
	"testing"

	"bnema.dev/libnefer/gui/internal/css"
	"bnema.dev/libnefer/gui/internal/layout"
	"bnema.dev/libnefer/gui/internal/presentation/session"
	"bnema.dev/libnefer/gui/internal/render"
	"bnema.dev/libnefer/gui/internal/text"
	"github.com/go-text/typesetting/font"
	"github.com/stretchr/testify/require"
)

func TestSetStyles(t *testing.T) {
	h := newCellsHarness(t)
	h.r.Resize(320, 200, 1)
	require.True(t, h.render(t))
	h.follow(t)
	require.False(t, h.render(t))
	small := h.area.Height
	require.NoError(t, h.r.SetStyles(`app { display: flex; flex-direction: column; height: 100%; } nonsense { cells { flex-grow: 1; font-family: "Noto Sans"; font-size: 32px; }`))
	require.True(t, h.render(t), "no frame after SetStyles")
	require.NoError(t, h.r.SetStyles(`app { display: flex; flex-direction: column; height: 100%; } cells { nonsense: 1; flex-grow: 1; font-family: "Noto Sans"; font-size: 32px; }`))
	for h.render(t) {
	}
	require.Greater(t, h.area.Height, 1.8*small)
	_, waits := h.r.Deadline()
	require.False(t, waits)
	require.False(t, h.render(t), "a further frame")
	require.NoError(t, h.r.Close())
	require.ErrorIs(t, h.r.SetStyles(""), errClosed)
}

func TestSetTextLookRequestsOneFrame(t *testing.T) {
	h := newCellsHarness(t)
	h.r.Resize(320, 200, 1)
	require.True(t, h.render(t))
	h.follow(t)
	look := TextLook{Thickness: 1, Backdrop: color.NRGBA{A: 255}, Hint: true}
	h.r.SetTextLook(look)
	require.True(t, h.render(t))
	require.False(t, h.render(t))
	h.r.SetTextLook(look)
	require.False(t, h.render(t), "the look did not change")
}

func TestRendererHasFamily(t *testing.T) {
	h := newCellsHarness(t)
	require.True(t, h.r.HasFamily("noto sans"))
	require.True(t, h.r.HasFamily("system-ui"))
	require.False(t, h.r.HasFamily("Noto Sanz"))
}

// preparing is a headless target that prepares its frames as the GPU one does.
type preparing struct {
	headlessTarget
	p *render.Preparer
}

func (t *preparing) SetTextLook(look layout.TextLook) { t.p.SetText(look) }
func (t *preparing) DropGlyphs()                      { t.p.Atlas.Clear() }

func (t *preparing) Draw(display []layout.Command, scale float64, out *session.Output) (bool, error) {
	if _, err := t.p.Prepare(display, scale, int(t.w), int(t.h)); err != nil {
		return false, err
	}
	return t.headlessTarget.Draw(display, scale, out)
}

func TestRestylingDropsOldGlyphs(t *testing.T) {
	p, err := render.NewPreparer(1024, 4)
	require.NoError(t, err)
	r, err := newRenderer(RendererConfig{}, &preparing{p: p}, text.DirectorySource("../../testdata/fonts"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = r.Close() })
	r.Resize(1000, 400, 1)
	grid := CellGrid{Cols: 90, Rows: 1, Cells: make([]Cell, 90)}
	label := ""
	for i := range grid.Cells {
		grid.Cells[i] = Cell{Rune: rune('!' + i), Attrs: CellAttrs(i % 2), Fg: color.NRGBA{A: 255}}
		label += string(rune('!' + i))
	}
	var out Output
	for i := range 100 {
		sheet := fmt.Sprintf(`app { font-size: %dpx; } cells { height: 60px; font-family: "Adwaita Sans"; font-weight: %d; }`, 20+i%20, 100+100*(i%9))
		require.NoError(t, r.SetStyles(sheet))
		r.SetTextLook(TextLook{Hint: i%2 == 0, Thickness: float64(i) / 100})
		frames := 0
		for {
			ok, err := r.Render(&out, &grid, func(f *Frame, g *CellGrid) {
				root := f.Root()
				root.Cells(g)
				root.Text(label)
			})
			require.NoError(t, err)
			if !ok {
				break
			}
			frames++
			require.Less(t, frames, 5)
		}
		_, waits := r.Deadline()
		require.False(t, waits)
	}
	require.Equal(t, 1, p.Atlas.PagesUsed())
}

// A style change keeps the focus, the text being edited and the scroll offsets.
func TestSetStylesKeepsState(t *testing.T) {
	r, err := NewHeadlessRenderer(RendererConfig{}, text.DirectorySource("../../testdata/fonts"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = r.Close() })
	r.Resize(300, 200, 1)
	value := ""
	var out Output
	render := func() {
		for range 5 {
			ok, err := r.Render(&out, &value, func(f *Frame, v *string) {
				root := f.Root()
				root.Input("Name", v, Key("name"))
				list := root.Scroll(Key("scroll"), Inline("height:50px"))
				list.Box(Inline("height:1000px"))
			})
			require.NoError(t, err)
			if !ok {
				return
			}
		}
	}
	render()
	r.Focus("name")
	render()
	r.Input(&Input{Kind: InputKey, Keysym: 'a', Text: []byte("a"), Pressed: true})
	render()
	scroll := idKey(r.rt.committed.children[1].identity)
	r.rt.setScroll(scroll, layout.Size{H: 120})
	require.NoError(t, r.SetStyles("app { font-size: 30px; }"))
	render()
	require.True(t, r.FocusWithin("name"))
	require.Equal(t, 120.0, r.rt.state.scroll[scroll].H)
	r.Input(&Input{Kind: InputKey, Keysym: 'b', Text: []byte("b"), Pressed: true})
	render()
	require.Equal(t, "ab", value)
}

// Sizes a virtual list measured under the old styles do not outlive them.
func TestSetStylesForgetsMeasures(t *testing.T) {
	h := newHScroll(t, hscrollSheet)
	wide := h.r.committed.children[0].widest
	require.Positive(t, wide)
	h.r.setStyles(css.Compile(css.UA(), css.Parse(hscrollSheet+" text { font-size: 8px; }")))
	h.build()
	h.build()
	require.InDelta(t, wide/2, h.r.committed.children[0].widest, wide/10)

	b := newBlockList(t, 100, []Block{{After: 1, Key: "a", Estimate: 30}}, map[string]float64{"a": 50})
	b.wheel(400) // the block is not built any more
	require.Equal(t, 50.0, b.list().bstate.heights["a"])
	b.r.setStyles(css.Compile(css.UA(), css.Sheet{}))
	b.build()
	require.NotContains(t, b.list().bstate.heights, "a")
}

func TestCellsInheritWeightAndLineHeight(t *testing.T) {
	h := newCellsHarness(t)
	h.grid.BoldWeight = 900
	paint := func(sheet string) *layout.CellPaint {
		t.Helper()
		require.NoError(t, h.r.SetStyles(sheet))
		h.r.Resize(320, 200, 1.25)
		for h.render(t) {
		}
		for _, cmd := range h.r.rt.output.Display {
			if cmd.Op == "cells" {
				return cmd.Cells
			}
		}
		t.Fatal("no grid")
		return nil
	}
	const cells = ` cells { height: 100px; font-family: "Adwaita Sans"; font-size: 16px; }`
	normal := paint(cells)
	height := h.area.Height
	weight := func(p *layout.CellPaint, bold bool) float32 {
		return p.Font.Glyph('x', bold, false).Face.Variations[0].Value
	}
	require.Equal(t, []float32{400, 900}, []float32{weight(normal, false), weight(normal, true)})
	light := paint(`app { font-weight: 300; line-height: 2; }` + cells)
	require.Equal(t, []float32{300, 900}, []float32{weight(light, false), weight(light, true)})
	require.Equal(t, 32.0, h.area.Height)
	require.Equal(t, 3, h.area.Rows)
	paint(`app { line-height: 40px; }` + cells + ` cells { line-height: normal; }`)
	require.Equal(t, height, h.area.Height)
	paint(cells + ` cells { line-height: 0; }`)
	require.Equal(t, 0.8, h.area.Height)
}

// Weights of one variable font in one frame each keep their widths, their
// glyphs and, in an editor, their caret.
func TestVariableWeightsInOneFrame(t *testing.T) {
	p, err := render.NewPreparer(1024, 4)
	require.NoError(t, err)
	r, err := newRenderer(RendererConfig{}, &preparing{p: p}, text.DirectorySource("../../testdata/fonts"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = r.Close() })
	require.NoError(t, r.SetStyles(`app { font-family: "Adwaita Sans"; font-size: 20px; align-items: flex-start; display: flex; flex-direction: column; }
		.title { font-weight: 500; } .badge, input { font-weight: 700; } input { width: 300px; }`))
	r.Resize(400, 300, 1)
	const label = "minimum"
	value := label
	var out Output
	var probe float64
	for range 5 {
		if _, err := r.Render(&out, &value, func(f *Frame, v *string) {
			root := f.Root()
			root.Text(label)
			root.Text(label, Class("title"))
			root.Text(label, Class("badge"))
			root.Input("name", v, Key("name"))
			probe = root.TextWidth(label, Class("badge"))
		}); err != nil {
			t.Fatal(err)
		}
		r.Focus("name")
	}
	r.Input(&Input{Kind: InputKey, Keysym: 0xff57, Pressed: true}) // End
	_, err = r.Render(&out, &value, func(f *Frame, v *string) {
		root := f.Root()
		root.Text(label)
		root.Text(label, Class("title"))
		root.Text(label, Class("badge"))
		root.Input("name", v, Key("name"))
	})
	require.NoError(t, err)
	var widths []float64
	faces := map[*text.Face]bool{}
	var start, caret float64
	for _, cmd := range r.rt.output.Display {
		switch cmd.Op {
		case "text":
			run := cmd.Runs[0]
			last := run.Glyphs[len(run.Glyphs)-1]
			start = run.Glyphs[0].X
			widths = append(widths, last.X+last.Advance-start)
			faces[run.Face] = true
		case "caret":
			caret = cmd.Rect.X
		}
	}
	require.Len(t, widths, 4)
	require.Less(t, widths[0], widths[1])
	require.Less(t, widths[1], widths[2])
	require.Equal(t, widths[2], widths[3])
	require.Equal(t, widths[2], probe)
	require.InDelta(t, start+widths[3], caret, 0.01, "caret at the end")
	require.Len(t, faces, 3)
}

// drawnKeys are the atlas keys of the text of the last frame.
func drawnKeys(t *testing.T, r *Renderer) (keys []text.Key) {
	t.Helper()
	for _, cmd := range r.rt.output.Display {
		for _, run := range cmd.Runs {
			for _, g := range run.Glyphs {
				key, err := text.GlyphKey(run.Face, font.GID(g.ID), run.Size, g.X, run.Face.Variations)
				require.NoError(t, err)
				keys = append(keys, key)
			}
		}
	}
	return keys
}

// Glyphs of the old styles leave the atlas although the look stays the same.
func TestSetStylesDropsGlyphs(t *testing.T) {
	p, err := render.NewPreparer(1024, 4)
	require.NoError(t, err)
	r, err := newRenderer(RendererConfig{}, &preparing{p: p}, text.DirectorySource("../../testdata/fonts"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = r.Close() })
	r.Resize(300, 200, 1)
	model := 0
	var out Output
	draw := func() []text.Key {
		_, err := r.Render(&out, &model, func(f *Frame, _ *int) { f.Root().Text("Hi") })
		require.NoError(t, err)
		return drawnKeys(t, r)
	}
	old := draw()
	require.NotEmpty(t, old)
	require.NoError(t, r.SetStyles("app { font-size: 33px; }"))
	for _, key := range draw() {
		require.NotContains(t, old, key)
		_, ok := p.Atlas.Peek(key)
		require.True(t, ok)
	}
	for _, key := range old {
		_, ok := p.Atlas.Peek(key)
		require.False(t, ok, "an old glyph is kept")
	}
}
