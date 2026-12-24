//go:build linux

package session

import (
	"errors"
	"image"
	"slices"
	"strconv"
	"strings"
	"testing"

	"bnema.dev/libnefer/gui/internal/layout"
	"bnema.dev/libnefer/gui/internal/presentation/vkdevice"
	"golang.org/x/sys/unix"
)

// A frame that cannot be built or recorded leaves its buffer available.
func TestGPUTargetFailedDrawKeepsBuffer(t *testing.T) {
	tg := newGPUTarget(t, gpuConfig(t), 16, 16)
	draw(t, tg, fill(red, 16, 16))
	waitFrames(t, tg)
	for _, tc := range []struct {
		name  string
		cmds  []layout.Command
		scale float64
		want  string
	}{
		{"scale", fill(red, 1, 1), 0, "scale"},
		{"operation", []layout.Command{{Op: "nope"}}, 1, "nope"},
		{"image too large", []layout.Command{{Op: "image", Opacity: 1, Rect: layout.Rect{W: 4, H: 4}, Image: image.NewNRGBA(image.Rect(0, 0, 1<<20, 1))}}, 1, "invalid dimensions"},
	} {
		// More failures than there are buffers.
		for range 4 {
			var out Output
			ok, err := tg.Draw(tc.cmds, tc.scale, &out)
			if ok || err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("%s: %v %v", tc.name, ok, err)
			}
		}
	}
	src := image.NewNRGBA(image.Rect(0, 0, 1, 1))
	src.SetNRGBA(0, 0, green)
	out := draw(t, tg, []layout.Command{{Op: "image", Opacity: 1, Rect: layout.Rect{W: 4, H: 4}, Image: src}})
	draw(t, tg, fill(red, 16, 16))
	if got := pixel(t, tg, out.Buffer, 2, 2); got != green {
		t.Fatalf("image pixel %v", got)
	}
}

func TestGPUTargetRefusedConfigurations(t *testing.T) {
	cfg := gpuConfig(t)
	before := openFDs(t)
	unknown := cfg
	unknown.MainDevice = unix.Mkdev(226, 250)
	if tg, err := NewTarget(unknown); tg != nil || err == nil || !strings.Contains(err.Error(), "no Vulkan DRM device matches") {
		t.Fatalf("unknown device: %v %v", tg, err)
	}
	if after := openFDs(t); after != before {
		t.Fatalf("descriptors %d -> %d", before, after)
	}
	for name, change := range map[string]func(*TargetConfig){
		"no formats": func(c *TargetConfig) { c.Formats = nil },
		"unknown modifier": func(c *TargetConfig) {
			c.Formats = []vkdevice.Format{{FourCC: vkdevice.XRGB8888, Modifier: 1<<56 - 1}}
		},
		"no alpha format": func(c *TargetConfig) {
			c.Transparent = true
			c.Formats = slices.DeleteFunc(slices.Clone(c.Formats), func(f vkdevice.Format) bool { return f.FourCC == vkdevice.ARGB8888 })
		},
	} {
		t.Run(name, func(t *testing.T) {
			refused := cfg
			change(&refused)
			tg := newGPUTarget(t, refused, 16, 16)
			var out Output
			if ok, err := tg.Draw(nil, 1, &out); ok || err == nil || !strings.Contains(err.Error(), "modifier") || len(tg.Slots) != 0 {
				t.Fatalf("%v %v slots %d", ok, err, len(tg.Slots))
			}
		})
	}
}

// withFDLimit runs f while only spare more descriptors can be opened.
func withFDLimit(t *testing.T, spare int, f func()) {
	t.Helper()
	var old unix.Rlimit
	if err := unix.Getrlimit(unix.RLIMIT_NOFILE, &old); err != nil {
		t.Fatal(err)
	}
	var fillers []int
	defer func() {
		for _, fd := range fillers {
			_ = unix.Close(fd)
		}
	}()
	// The limit bounds descriptor numbers: fill every hole below the highest.
	highest := 0
	for n := range 1024 {
		if _, err := unix.FcntlInt(uintptr(n), unix.F_GETFD, 0); err == nil {
			highest = n
		}
	}
	for {
		fd, err := unix.Dup(0)
		if err != nil {
			t.Fatal(err)
		}
		if fd > highest {
			_ = unix.Close(fd)
			break
		}
		fillers = append(fillers, fd)
	}
	limit := old
	limit.Cur = uint64(highest + 1 + spare)
	if err := unix.Setrlimit(unix.RLIMIT_NOFILE, &limit); err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := unix.Setrlimit(unix.RLIMIT_NOFILE, &old); err != nil {
			t.Fatal(err)
		}
	}()
	f()
}

// Running out of descriptors at any step of NewTarget leaks none.
func TestGPUTargetOpenFailures(t *testing.T) {
	cfg := gpuConfig(t)
	before := openFDs(t)
	failures := 0
	for spare := 0; spare < 64; spare++ {
		var tg *Target
		var err error
		withFDLimit(t, spare, func() { tg, err = NewTarget(cfg) })
		if err == nil {
			if err := tg.Close(); err != nil {
				t.Fatal(err)
			}
		} else {
			failures++
		}
		if after := openFDs(t); after != before {
			t.Fatalf("spare %d (%v): descriptors %d -> %d", spare, err, before, after)
		}
		if err == nil {
			t.Logf("NewTarget failed %d times before it had enough descriptors", failures)
			if failures == 0 {
				t.Fatal("no failure was triggered")
			}
			return
		}
	}
	t.Fatal("NewTarget never succeeded")
}

// Running out of descriptors while images are built keeps the previous ones
// and leaks none.
func TestGPUTargetBuildFailureKeepsImages(t *testing.T) {
	cfg := gpuConfig(t)
	for _, resize := range []bool{false, true} {
		t.Run("resize="+strconv.FormatBool(resize), func(t *testing.T) {
			tg := newGPUTarget(t, cfg, 16, 16)
			slots := 0
			if resize {
				draw(t, tg, fill(red, 16, 16))
				waitFrames(t, tg)
				slots = len(tg.Slots)
				tg.Resize(32, 32)
			}
			before := openFDs(t)
			// Three descriptors per image.
			for spare := range 9 {
				var out Output
				var ok bool
				var err error
				withFDLimit(t, spare, func() { ok, err = tg.Draw(fill(green, 32, 32), 1, &out) })
				if ok || err == nil || len(tg.Slots) != slots || openFDs(t) != before {
					t.Fatalf("spare %d: ok=%v err=%v slots %d, descriptors %d -> %d", spare, ok, err, len(tg.Slots), before, openFDs(t))
				}
			}
			out := draw(t, tg, fill(green, 32, 32))
			if got := pixel(t, tg, out.Buffer, 0, 0); got != green {
				t.Fatalf("after recovery: %v", got)
			}
		})
	}
}

// A failure after the submission breaks the target for good; Close still frees
// everything.
func TestGPUTargetFailureAfterSubmit(t *testing.T) {
	tg := newGPUTarget(t, gpuConfig(t), 16, 16)
	draw(t, tg, fill(red, 16, 16))
	waitFrames(t, tg)
	var out Output
	var ok bool
	var broken error
	// The acquire fence export is the first thing that needs a descriptor.
	withFDLimit(t, 0, func() { ok, broken = tg.Draw(fill(green, 16, 16), 1, &out) })
	if ok || broken == nil || !strings.Contains(broken.Error(), "presentation pipeline broken") {
		t.Fatalf("failure after submission: %v %v", ok, broken)
	}
	if ok, err := tg.Draw(fill(green, 16, 16), 1, &out); ok || err != broken {
		t.Fatalf("after failure: %v %v", ok, err)
	}
}

// A release that fails once the point is taken cannot be retried: the target is
// broken and says so again, rather than losing the buffer silently.
func TestGPUTargetFailedReleaseIsSticky(t *testing.T) {
	tg := newGPUTarget(t, gpuConfig(t), 16, 16)
	out := draw(t, tg, fill(red, 16, 16))
	waitFrames(t, tg)
	if err := tg.Node.Signal(tg.Slots[out.Buffer].ReleaseHandle, out.ReleasePoint); err != nil {
		t.Fatal(err)
	}
	var failed error
	// Exporting the release fence needs a descriptor.
	withFDLimit(t, 0, func() { failed = tg.Released(out.Buffer) })
	if !errors.Is(failed, unix.EMFILE) || !strings.Contains(failed.Error(), "presentation pipeline broken") {
		t.Fatalf("failed release: %v", failed)
	}
	for _, id := range []uint64{out.Buffer, 999} {
		if err := tg.Released(id); err != failed {
			t.Fatalf("Released(%d) after the failure: %v", id, err)
		}
	}
	var next Output
	if ok, err := tg.Draw(fill(red, 16, 16), 1, &next); ok || err != failed {
		t.Fatalf("Draw after the failure: %v %v", ok, err)
	}
}
