//go:build linux

package session

import (
	"os"
	"testing"

	"bnema.dev/libnefer/gui/internal/layout"
	"bnema.dev/libnefer/gui/internal/presentation/vkdevice"
	"bnema.dev/libnefer/gui/motion"
	"golang.org/x/sys/unix"
)

// BenchmarkGPUGroup draws a frame of 2560 by 1440 and waits for the GPU.
func BenchmarkGPUGroup(b *testing.B) {
	path := os.Getenv("RENDER_NODE")
	if path == "" {
		b.Skip("opt in with RENDER_NODE=/dev/dri/renderD...")
	}
	var stat unix.Stat_t
	if err := unix.Stat(path, &stat); err != nil {
		b.Fatal(err)
	}
	cfg := TargetConfig{MainDevice: uint64(stat.Rdev)}
	d, err := vkdevice.Open(vkdevice.DeviceIdentity(cfg.MainDevice))
	if err != nil {
		b.Fatal(err)
	}
	mods, err := d.ExportableModifiers()
	d.Close()
	if err != nil {
		b.Fatal(err)
	}
	for m := range mods {
		cfg.Formats = append(cfg.Formats, vkdevice.Format{FourCC: vkdevice.XRGB8888, Modifier: m})
	}
	for _, tc := range []struct {
		name   string
		change func(*motion.Look)
	}{
		{"still", func(*motion.Look) {}},
		{"fade", func(l *motion.Look) { l.Opacity = 0.5 }},
		{"blur 12", func(l *motion.Look) { l.Blur = 12 }},
		{"blur 40", func(l *motion.Look) { l.Blur = 40 }},
	} {
		b.Run(tc.name, func(b *testing.B) {
			tg, err := NewTarget(cfg)
			if err != nil {
				b.Fatal(err)
			}
			defer func() { _ = tg.Close() }()
			tg.Resize(2560, 1440)
			l := motion.Still
			tc.change(&l)
			full := fill(red, 2560, 1440)[0]
			cmds := []layout.Command{{Op: "group-push", Group: &layout.Group{Look: l, Box: full.Rect}}, full, {Op: "group-pop"}}
			for b.Loop() {
				var out Output
				if ok, err := tg.Draw(cmds, 1, &out); !ok || err != nil {
					b.Fatal(ok, err)
				}
				slot := tg.Slots[out.Buffer]
				if err := slot.Frame.Wait(); err != nil {
					b.Fatal(err)
				}
				if err := tg.Node.Signal(slot.ReleaseHandle, out.ReleasePoint); err != nil {
					b.Fatal(err)
				}
				if err := tg.Released(out.Buffer); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}
