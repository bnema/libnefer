//go:build linux

package session

import (
	"image"
	"image/color"
	"math"
	"testing"

	"bnema.dev/libnefer/gui/internal/layout"
	"bnema.dev/libnefer/gui/internal/text"
)

func toLinear(v float64) float64 {
	if v <= 0.04045 {
		return v / 12.92
	}
	return math.Pow((v+0.055)/1.055, 2.4)
}

func toSRGB(v float64) float64 {
	if v <= 0.0031308 {
		return v * 12.92
	}
	return 1.055*math.Pow(v, 1/2.4) - 0.055
}

// Text of a grid with weight 1 looks as if it were blended in linear light, on
// the Bg of its cell or on the backdrop, and box drawing characters stay exact.
func TestGPUCellThickness(t *testing.T) {
	const w, h = 40, 40
	tg := newGPUTarget(t, gpuConfig(t), w, h)
	catalog, err := text.Load(text.DirectorySource("../../../testdata/fonts"))
	if err != nil {
		t.Fatal(err)
	}
	f := text.NewEngine(catalog).CellFont([]string{"Noto Sans"}, 400, 700)
	black, white := color.NRGBA{A: 255}, color.NRGBA{255, 255, 255, 255}
	show := func(r rune, fg, bg, backdrop color.NRGBA, weight float64) *image.NRGBA {
		t.Helper()
		g := &layout.CellGrid{Cols: 1, Rows: 1, Cells: []layout.Cell{{Rune: r, Fg: fg, Bg: bg}}, Text: layout.TextLook{Thickness: weight, Backdrop: backdrop}}
		cmds := append(fill(backdrop, w, h), layout.Command{Op: "cells", Rect: layout.Rect{W: w, H: h}, Opacity: 1, Cells: &layout.CellPaint{Grid: g, Font: f, Size: 28}})
		out := draw(t, tg, cmds)
		waitFrames(t, tg)
		img, err := tg.Readback(out.Buffer)
		if err != nil {
			t.Fatal(err)
		}
		release(t, tg, out)
		return img
	}
	m := f.Metrics(28)
	each := func(check func(x, y int)) {
		for y := range min(h, m.Height) {
			for x := range min(w, m.Width) {
				check(x, y)
			}
		}
	}
	coverage := show('S', white, color.NRGBA{}, black, 0)
	for _, tt := range []struct {
		name             string
		fg, bg, backdrop color.NRGBA
	}{
		{"light on the backdrop", white, color.NRGBA{}, color.NRGBA{20, 20, 20, 255}},
		{"black on a white cell", black, white, black},
		{"gray on gray", color.NRGBA{120, 120, 120, 255}, color.NRGBA{200, 200, 200, 255}, black},
	} {
		t.Run(tt.name, func(t *testing.T) {
			img, under := show('S', tt.fg, tt.bg, tt.backdrop, 1), tt.bg
			if under.A == 0 {
				under = tt.backdrop
			}
			from, to := toLinear(float64(under.R)/255), toLinear(float64(tt.fg.R)/255)
			each(func(x, y int) {
				c := float64(coverage.NRGBAAt(x, y).R) / 255
				want := 255 * toSRGB(to*c+from*(1-c))
				if got := float64(img.NRGBAAt(x, y).R); math.Abs(got-want) > 1.5 {
					t.Fatalf("pixel %d,%d with coverage %.2f: %v, want %.1f", x, y, c, got, want)
				}
			})
		})
	}
	t.Run("equal luminance", func(t *testing.T) {
		gray := color.NRGBA{90, 90, 90, 255}
		img := show('S', gray, gray, black, 1)
		each(func(x, y int) {
			if got := img.NRGBAAt(x, y); got != gray {
				t.Fatalf("pixel %d,%d: %v", x, y, got)
			}
		})
	})
	t.Run("heavier up to 2", func(t *testing.T) {
		for _, c := range [][2]color.NRGBA{{white, black}, {black, white}} {
			last := -1
			for _, weight := range []float64{1, 1.5, 2} {
				img, ink := show('S', c[0], c[1], black, weight), 0
				each(func(x, y int) {
					v := int(img.NRGBAAt(x, y).R)
					ink += max(v-int(c[1].R), int(c[1].R)-v)
				})
				if ink <= last {
					t.Fatalf("ink %d at weight %v, %d below it", ink, weight, last)
				}
				last = ink
			}
		}
	})
	t.Run("box drawing", func(t *testing.T) {
		plain, img := show('╱', white, color.NRGBA{}, black, 0), show('╱', white, color.NRGBA{}, black, 2)
		each(func(x, y int) {
			if img.NRGBAAt(x, y) != plain.NRGBAAt(x, y) {
				t.Fatalf("pixel %d,%d: %v, want %v", x, y, img.NRGBAAt(x, y), plain.NRGBAAt(x, y))
			}
		})
	})
}
