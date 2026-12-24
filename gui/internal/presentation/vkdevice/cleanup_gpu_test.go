//go:build linux

package vkdevice

import (
	"maps"
	"os"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"bnema.dev/libnefer/gui/internal/presentation/shaders"
	"golang.org/x/sys/unix"
)

// gpuNode returns the render node named by RENDER_NODE, or skips.
func gpuNode(t *testing.T) string {
	t.Helper()
	path := os.Getenv("RENDER_NODE")
	if path == "" {
		t.Skip("opt in with RENDER_NODE=/dev/dri/renderD...")
	}
	// The runtime opens its epoll and eventfd at the first timer: not a leak.
	time.AfterFunc(time.Hour, func() {}).Stop()
	return path
}

func nodeIdentity(t *testing.T, path string) Identity {
	t.Helper()
	var stat unix.Stat_t
	if err := unix.Stat(path, &stat); err != nil {
		t.Fatal(err)
	}
	return DeviceIdentity(uint64(stat.Rdev))
}

// openGPU opens the RENDER_NODE device under the validation layer when it is
// installed. At the end of the test it closes the device and fails on any
// validation error, which includes objects still alive at vkDestroyDevice.
func openGPU(t *testing.T) *Device {
	t.Helper()
	id := nodeIdentity(t, gpuNode(t))
	// Mesa writes its shader cache from a background thread, whose temporary
	// files would disturb the descriptor counts.
	t.Setenv("MESA_SHADER_CACHE_DISABLE", "true")
	t.Setenv("GUI_VULKAN_VALIDATION", "1")
	d, err := Open(id)
	if err != nil && strings.Contains(err.Error(), "unavailable") {
		t.Logf("running without validation: %v", err)
		t.Setenv("GUI_VULKAN_VALIDATION", "")
		d, err = Open(id)
	}
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		d.Close()
		if messages := d.Validation.Messages(); len(messages) > 0 {
			t.Errorf("Vulkan validation errors: %v", messages)
		}
	})
	return d
}

// requireValidation skips a test that could not see what it checks: only the
// validation layer reports Vulkan objects left alive.
func requireValidation(t *testing.T, d *Device) {
	t.Helper()
	if d.Validation == nil {
		t.Skip("needs the Vulkan validation layer VK_LAYER_KHRONOS_validation")
	}
}

func openFDs(t *testing.T) int {
	t.Helper()
	entries, err := os.ReadDir("/proc/self/fd")
	if err != nil {
		t.Fatal(err)
	}
	return len(entries)
}

func exportableModifiers(t *testing.T, d *Device) []uint64 {
	t.Helper()
	mods, err := d.ExportableModifiers()
	if err != nil {
		t.Fatal(err)
	}
	if len(mods) == 0 {
		t.Fatal("no exportable modifier")
	}
	return slices.Sorted(maps.Keys(mods))
}

// withFDLimit runs f while only spare more descriptors can be opened.
func withFDLimit(t *testing.T, spare int, f func()) {
	t.Helper()
	var old unix.Rlimit
	if err := unix.Getrlimit(unix.RLIMIT_NOFILE, &old); err != nil {
		t.Fatal(err)
	}
	// The limit bounds descriptor numbers: fill every hole below the highest.
	entries, err := os.ReadDir("/proc/self/fd")
	if err != nil {
		t.Fatal(err)
	}
	highest := 0
	for _, e := range entries {
		n, err := strconv.Atoi(e.Name())
		if err != nil {
			t.Fatal(err)
		}
		if _, err := unix.FcntlInt(uintptr(n), unix.F_GETFD, 0); err == nil {
			highest = max(highest, n)
		}
	}
	var fillers []int
	defer func() {
		for _, fd := range fillers {
			_ = unix.Close(fd)
		}
	}()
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

// A pipeline that cannot be built frees what it had already created.
func TestGPUPipelineFailureCleansUp(t *testing.T) {
	d := openGPU(t)
	requireValidation(t, d)
	vertex, fragment := shaders.ListVertex, shaders.ListFragment
	defer func() { shaders.ListVertex, shaders.ListFragment = vertex, fragment }()
	for _, broken := range []*[]byte{&shaders.ListVertex, &shaders.ListFragment} {
		shaders.ListVertex, shaders.ListFragment = vertex, fragment
		*broken = nil
		p, err := d.NewListPipeline(16, 16)
		if p != nil || err == nil || !strings.Contains(err.Error(), "invalid embedded SPIR-V") {
			t.Fatalf("pipeline with a broken shader: %v %v", p, err)
		}
	}
}

// A failed DMA-BUF export frees the image and memory already created; the
// validation layer reports them otherwise.
func TestGPUExportFailureCleansUp(t *testing.T) {
	d := openGPU(t)
	requireValidation(t, d)
	mod := Modifier{DRMFormat: XRGB8888, Value: exportableModifiers(t, d)[0]}
	before := openFDs(t)
	withFDLimit(t, 0, func() {
		img, err := d.AllocateImage(16, 16, mod)
		if err == nil || img != nil || !strings.Contains(err.Error(), "export DMA-BUF") {
			t.Errorf("export without descriptors: %v %v", img, err)
		}
	})
	if after := openFDs(t); after != before {
		t.Fatalf("descriptors: %d before, %d after", before, after)
	}
}
