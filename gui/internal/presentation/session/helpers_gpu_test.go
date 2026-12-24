//go:build linux

package session

import (
	"image/color"
	"maps"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"bnema.dev/libnefer/gui/internal/css"
	"bnema.dev/libnefer/gui/internal/layout"
	"bnema.dev/libnefer/gui/internal/presentation/vkdevice"
	"bnema.dev/purego-vulkan/vulkan"
	"golang.org/x/sys/unix"
)

// gpuConfig describes the RENDER_NODE device with every modifier it exports, or
// skips. It enables the validation layer when it is installed.
func gpuConfig(t *testing.T) TargetConfig {
	t.Helper()
	path := os.Getenv("RENDER_NODE")
	if path == "" {
		t.Skip("opt in with RENDER_NODE=/dev/dri/renderD...")
	}
	// The runtime opens its epoll and eventfd at the first timer: not a leak.
	time.AfterFunc(time.Hour, func() {}).Stop()
	var stat unix.Stat_t
	if err := unix.Stat(path, &stat); err != nil {
		t.Fatal(err)
	}
	cfg := TargetConfig{MainDevice: uint64(stat.Rdev)}
	// Mesa writes its shader cache from a background thread, whose temporary
	// files would disturb the descriptor counts.
	t.Setenv("MESA_SHADER_CACHE_DISABLE", "true")
	t.Setenv("GUI_VULKAN_VALIDATION", "1")
	d, err := vkdevice.Open(vkdevice.DeviceIdentity(cfg.MainDevice))
	if err != nil && strings.Contains(err.Error(), "unavailable") {
		t.Logf("running without validation: %v", err)
		t.Setenv("GUI_VULKAN_VALIDATION", "")
		d, err = vkdevice.Open(vkdevice.DeviceIdentity(cfg.MainDevice))
	}
	if err != nil {
		t.Fatal(err)
	}
	// Also warms up the loader, which keeps descriptors after its first use.
	defer d.Close()
	mods, err := d.ExportableModifiers()
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range slices.Sorted(maps.Keys(mods)) {
		cfg.Formats = append(cfg.Formats, vkdevice.Format{FourCC: vkdevice.XRGB8888, Modifier: m}, vkdevice.Format{FourCC: vkdevice.ARGB8888, Modifier: m})
	}
	return cfg
}

func openFDs(t *testing.T) int {
	t.Helper()
	entries, err := os.ReadDir("/proc/self/fd")
	if err != nil {
		t.Fatal(err)
	}
	return len(entries)
}

// newGPUTarget returns a w by h target with readback. At the end of the test it
// is closed: no descriptor may remain and validation, which also reports
// Vulkan objects alive at vkDestroyDevice, must be silent.
func newGPUTarget(t *testing.T, cfg TargetConfig, w, h int32) *Target {
	t.Helper()
	before := openFDs(t)
	tg, err := NewTarget(cfg)
	if err != nil {
		t.Fatal(err)
	}
	tg.EnableReadback()
	tg.Resize(w, h)
	validation := tg.Device.Validation
	t.Cleanup(func() {
		if err := tg.Close(); err != nil {
			t.Errorf("close: %v", err)
		}
		if messages := validation.Messages(); len(messages) > 0 {
			t.Errorf("Vulkan validation errors: %v", messages)
		}
		if after := openFDs(t); after != before {
			t.Errorf("descriptors: %d before the target, %d after Close", before, after)
		}
	})
	return tg
}

var (
	red   = color.NRGBA{255, 0, 0, 255}
	green = color.NRGBA{0, 255, 0, 255}
	blue  = color.NRGBA{0, 0, 255, 255}
)

// fill is a display list with one rectangle at the origin.
func fill(c color.NRGBA, w, h float64) []layout.Command {
	return []layout.Command{{Op: "rect", Rect: layout.Rect{W: w, H: h}, Opacity: 1, Color: css.Color{R: float64(c.R) / 255, G: float64(c.G) / 255, B: float64(c.B) / 255, A: float64(c.A) / 255}}}
}

// waitFrames waits for the GPU work submitted so far.
func waitFrames(t *testing.T, tg *Target) {
	t.Helper()
	for _, slot := range tg.Slots {
		ready, err := slot.Frame.Ready()
		if !ready && err == nil {
			err = vulkan.Check(tg.Device.Dispatch.WaitForFences(tg.Device.Logical, 1, &slot.Frame.Done, 1, uint64(5*time.Second)))
			if err == nil {
				ready, err = slot.Frame.Ready()
			}
		}
		if !ready || err != nil {
			t.Fatalf("frame not done in time: %v %v", ready, err)
		}
	}
}

// draw presents one frame, waiting for the GPU when the target asks for it.
func draw(t *testing.T, tg *Target, cmds []layout.Command) Output {
	t.Helper()
	var out Output
	for range 3 {
		ok, err := tg.Draw(cmds, 1, &out)
		if err != nil {
			t.Fatal(err)
		}
		if ok {
			return out
		}
		if !tg.Waiting() {
			break
		}
		waitFrames(t, tg)
	}
	t.Fatalf("no frame: waiting=%v slots=%d", tg.Waiting(), len(tg.Slots))
	return out
}

func noFrame(t *testing.T, tg *Target) {
	t.Helper()
	var out Output
	if ok, err := tg.Draw(fill(red, 4, 4), 1, &out); ok || err != nil || tg.Waiting() {
		t.Fatalf("expected no free buffer: ok=%v err=%v waiting=%v", ok, err, tg.Waiting())
	}
}

func pixel(t *testing.T, tg *Target, id uint64, x, y int) color.NRGBA {
	t.Helper()
	waitFrames(t, tg) // Readback itself waits without a deadline
	img, err := tg.Readback(id)
	if err != nil {
		t.Fatal(err)
	}
	return img.NRGBAAt(x, y)
}

func readable(t *testing.T, fd int, timeout time.Duration) bool {
	t.Helper()
	fds := []unix.PollFd{{Fd: int32(fd), Events: unix.POLLIN}}
	for {
		n, err := unix.Poll(fds, int(timeout.Milliseconds()))
		if err == unix.EINTR {
			continue
		}
		if err != nil {
			t.Fatal(err)
		}
		return n > 0
	}
}

// release plays the compositor: it signals the release point, waits for the
// notification and hands it to the target.
func release(t *testing.T, tg *Target, out Output) {
	t.Helper()
	slot := tg.Slots[out.Buffer]
	if err := tg.Node.Signal(slot.ReleaseHandle, out.ReleasePoint); err != nil {
		t.Fatal(err)
	}
	if !readable(t, out.ReleaseFD, time.Second) {
		t.Fatal("release eventfd silent after the release point signaled")
	}
	if err := tg.Released(out.Buffer); err != nil {
		t.Fatal(err)
	}
}
