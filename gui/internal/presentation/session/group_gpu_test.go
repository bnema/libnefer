//go:build linux

package session

import (
	"image"
	"image/color"
	"testing"

	"bnema.dev/libnefer/gui/internal/layout"
	"bnema.dev/libnefer/gui/motion"
)

// inGroup draws commands with a look whose box is 16, 16, 32, 32.
func inGroup(change func(*motion.Look), inside ...layout.Command) []layout.Command {
	l := motion.Still
	change(&l)
	push := layout.Command{Op: "group-push", Group: &layout.Group{Look: l, Box: layout.Rect{X: 16, Y: 16, W: 32, H: 32}}}
	return append(append([]layout.Command{push}, inside...), layout.Command{Op: "group-pop"})
}

func square(c color.NRGBA, x, y, size float64) layout.Command {
	cmd := fill(c, size, size)[0]
	cmd.Rect.X, cmd.Rect.Y = x, y
	return cmd
}

// drawn draws one frame of 64 by 64 and returns its pixels.
func drawn(t *testing.T, tg *Target, commands ...layout.Command) *image.NRGBA {
	t.Helper()
	out := draw(t, tg, commands)
	img, err := tg.Readback(out.Buffer)
	if err != nil {
		t.Fatal(err)
	}
	return img
}

func expect(t *testing.T, img *image.NRGBA, x, y int, want color.NRGBA, slack int, what string) {
	t.Helper()
	got := img.NRGBAAt(x, y)
	for _, d := range [3]int{int(got.R) - int(want.R), int(got.G) - int(want.G), int(got.B) - int(want.B)} {
		if d > slack || d < -slack {
			t.Errorf("%s: pixel %d,%d is %v, want %v", what, x, y, got, want)
			return
		}
	}
}

func TestGPUGroups(t *testing.T) {
	cfg := gpuConfig(t)
	black, back := color.NRGBA{A: 255}, square(blue, 0, 0, 64)
	for _, tc := range []struct {
		name     string
		commands []layout.Command
		check    func(img *image.NRGBA)
	}{
		{"fades as one picture", append([]layout.Command{back}, inGroup(func(l *motion.Look) { l.Opacity = 0.5 }, square(red, 16, 16, 32), square(green, 24, 24, 16))...), func(img *image.NRGBA) {
			expect(t, img, 18, 18, color.NRGBA{128, 0, 128, 255}, 2, "fade")
			expect(t, img, 32, 32, color.NRGBA{0, 128, 128, 255}, 2, "no red through the green")
			expect(t, img, 4, 4, blue, 0, "around")
		}},
		{"moves", inGroup(func(l *motion.Look) { l.X, l.Y = 8, -8 }, square(red, 16, 16, 32)), func(img *image.NRGBA) {
			expect(t, img, 24, 8, red, 0, "corner")
			expect(t, img, 55, 39, red, 0, "other corner")
			expect(t, img, 23, 8, black, 0, "before")
			expect(t, img, 56, 39, black, 0, "after")
		}},
		{"moves by half a pixel", inGroup(func(l *motion.Look) { l.X = 0.5 }, square(red, 16, 16, 32)), func(img *image.NRGBA) {
			expect(t, img, 16, 32, color.NRGBA{R: 128}, 2, "left edge")
			expect(t, img, 48, 32, color.NRGBA{R: 128}, 2, "right edge")
			expect(t, img, 17, 32, red, 1, "inside")
		}},
		{"scales", inGroup(func(l *motion.Look) { l.ScaleX, l.ScaleY = 0.5, 0.5 }, square(red, 16, 16, 32)), func(img *image.NRGBA) {
			expect(t, img, 25, 25, red, 1, "inside")
			expect(t, img, 38, 38, red, 1, "inside")
			expect(t, img, 22, 32, black, 1, "outside")
		}},
		{"cuts", inGroup(func(l *motion.Look) { l.Cut.Left = 0.5 }, square(red, 16, 16, 32)), func(img *image.NRGBA) {
			expect(t, img, 31, 32, black, 0, "hidden")
			expect(t, img, 32, 32, red, 0, "kept")
		}},
		{"blurs", inGroup(func(l *motion.Look) { l.Blur = 3 }, square(red, 16, 16, 32)), func(img *image.NRGBA) {
			expect(t, img, 32, 32, red, 3, "middle")
			expect(t, img, 16, 32, color.NRGBA{R: 137}, 14, "edge")
			expect(t, img, 32, 47, color.NRGBA{R: 137}, 14, "edge, the other way")
			expect(t, img, 2, 32, black, 1, "far")
			if r := img.NRGBAAt(13, 32).R; r < 20 || r > 80 {
				t.Errorf("blur outside the box: %d", r)
			}
		}},
		{"nest", append([]layout.Command{back}, inGroup(func(l *motion.Look) { l.Opacity = 0.5 },
			append(append([]layout.Command{square(red, 16, 16, 8)}, inGroup(func(l *motion.Look) { l.X = 8 }, square(green, 16, 24, 8))...), square(red, 40, 40, 8))...)...), func(img *image.NRGBA) {
			expect(t, img, 18, 18, color.NRGBA{128, 0, 128, 255}, 2, "before the inner one")
			expect(t, img, 26, 26, color.NRGBA{0, 128, 128, 255}, 2, "the inner one")
			expect(t, img, 18, 26, blue, 1, "where it was")
			expect(t, img, 42, 42, color.NRGBA{128, 0, 128, 255}, 2, "after the inner one")
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tg := newGPUTarget(t, cfg, 64, 64)
			tc.check(drawn(t, tg, tc.commands...))
		})
	}
}

// The pictures are used again by the next frames, follow the size of the window
// and are freed when nothing moves any more.
func TestGPUGroupsAcrossFrames(t *testing.T) {
	tg := newGPUTarget(t, gpuConfig(t), 64, 64)
	show := func(commands []layout.Command) *image.NRGBA {
		t.Helper()
		out := draw(t, tg, commands)
		img, err := tg.Readback(out.Buffer)
		if err != nil {
			t.Fatal(err)
		}
		release(t, tg, out)
		return img
	}
	for i := range 6 {
		x := float64(i)
		img := show(inGroup(func(l *motion.Look) { l.X, l.Blur = x, float64(i%2)/2 }, square(red, 16, 16, 32)))
		expect(t, img, 32, 32, red, 1, "frame")
		expect(t, img, 60, 60, color.NRGBA{}, 0, "nothing of the last one")
	}
	if len(tg.pipeline.Groups()) == 0 {
		t.Fatal("no picture is kept while things move")
	}
	tg.Resize(96, 80)
	expect(t, show(inGroup(func(l *motion.Look) { l.X, l.Blur = 40, 1 }, square(red, 16, 16, 32))), 72, 32, red, 1, "after a resize")
	if n := len(tg.pipeline.Groups()); n != 2 {
		t.Fatalf("%d pictures for a group and its blur", n)
	}
	for range 130 {
		show(fill(red, 8, 8))
	}
	if n := len(tg.pipeline.Groups()); n != 0 {
		t.Fatalf("%d pictures stay without a use", n)
	}
	expect(t, show(inGroup(func(l *motion.Look) { l.X = 1 }, square(red, 16, 16, 32))), 32, 32, red, 1, "again")
}
