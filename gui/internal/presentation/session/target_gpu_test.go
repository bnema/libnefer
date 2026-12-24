//go:build linux

package session

import (
	"errors"
	"image/color"
	"os"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
	"unsafe"

	"bnema.dev/libnefer/gui/internal/layout"
	"bnema.dev/libnefer/gui/internal/presentation/buffers"
	"bnema.dev/libnefer/gui/internal/presentation/vkdevice"
	"golang.org/x/sys/unix"
)

// importTimeline imports a syncobj descriptor as the compositor does
// (DRM_IOCTL_SYNCOBJ_FD_TO_HANDLE on the target's own node file).
func importTimeline(t *testing.T, node, fd int) uint32 {
	t.Helper()
	arg := struct {
		Handle, Flags uint32
		FD            int32
		Pad           uint32
		Point         uint64
	}{FD: int32(fd)}
	if _, _, errno := unix.Syscall(unix.SYS_IOCTL, uintptr(node), 0xc01864c2, uintptr(unsafe.Pointer(&arg))); errno != 0 {
		t.Fatalf("import timeline: %v", errno)
	}
	return arg.Handle
}

// nodeFD finds the descriptor the target's Node holds on the render node.
func nodeFD(t *testing.T, tg *Target) int {
	t.Helper()
	handle := tg.acquire
	entries, err := os.ReadDir("/proc/self/fd")
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		n, err := strconv.Atoi(e.Name())
		if err != nil {
			t.Fatal(err)
		}
		// Only the file that created the acquire handle knows it.
		arg := struct {
			Handle, Flags uint32
			FD            int32
			Pad           uint32
			Point         uint64
		}{Handle: handle, FD: -1}
		link, err := os.Readlink("/proc/self/fd/" + e.Name())
		if err != nil || !strings.HasPrefix(link, "/dev/dri/renderD") {
			continue
		}
		if _, _, errno := unix.Syscall(unix.SYS_IOCTL, uintptr(n), 0xc01864c1, uintptr(unsafe.Pointer(&arg))); errno == 0 {
			_ = unix.Close(int(arg.FD))
			return n
		}
	}
	t.Fatal("render node descriptor not found")
	return -1
}

func TestGPUTargetPresents(t *testing.T) {
	cfg := gpuConfig(t)
	tg := newGPUTarget(t, cfg, 0, 0)
	var out Output
	if ok, err := tg.Draw(fill(red, 4, 4), 1, &out); ok || err != nil {
		t.Fatalf("draw without a size: %v %v", ok, err)
	}
	tg.Resize(64, 32)
	out = draw(t, tg, fill(red, 8, 8))
	if w, h := tg.Size(); w != 64 || h != 32 || out.Width != 64 || out.Height != 32 || out.FourCC != vkdevice.XRGB8888 ||
		out.PlaneCount != 1 || out.Planes[0].Stride < 256 || !out.NewBuffer || !out.NewTimelines || out.ReleasePoint <= out.AcquirePoint {
		t.Fatalf("output %dx%d: %+v", w, h, out)
	}
	if length, err := unix.Seek(out.Planes[0].FD, 0, unix.SEEK_END); err != nil || length < int64(out.Planes[0].Offset)+32*int64(out.Planes[0].Stride) {
		t.Fatalf("DMA-BUF of %d bytes: %v", length, err)
	}

	// The compositor's view: both exported timelines, imported.
	node := nodeFD(t, tg)
	acquire, releases := importTimeline(t, node, out.Acquire.FD), importTimeline(t, node, out.Release.FD)
	defer func() {
		_ = tg.Node.Destroy(acquire)
		_ = tg.Node.Destroy(releases)
	}()
	if ok, err := tg.Node.WaitPoint(acquire, out.AcquirePoint, time.Second); !ok || err != nil {
		t.Fatalf("acquire point: %v %v", ok, err)
	}
	if got := pixel(t, tg, out.Buffer, 7, 7); got != red {
		t.Fatalf("drawn pixel %v", got)
	}
	if got := pixel(t, tg, out.Buffer, 8, 8); got != (color.NRGBA{}) {
		t.Fatalf("background pixel %v", got)
	}

	// A release that never comes blocks nothing and authorizes nothing.
	buffer := tg.Slots[out.Buffer].Buffer
	started := time.Now()
	if ok, err := tg.Node.WaitPoint(releases, out.ReleasePoint, 20*time.Millisecond); ok || err != nil {
		t.Fatalf("unsignaled release point: %v %v", ok, err)
	}
	if fd, err := tg.Node.ReleaseFence(releases, out.ReleasePoint); err == nil {
		_ = unix.Close(fd)
		t.Fatal("exported a fence for a point without one")
	} else if !errors.Is(err, unix.EINVAL) {
		t.Fatalf("fence of a point without one: %v", err)
	}
	if err := tg.Released(out.Buffer); err != nil {
		t.Fatal(err)
	}
	if time.Since(started) > time.Second || buffer.State != buffers.CompositorOwned || readable(t, out.ReleaseFD, 0) {
		t.Fatalf("after %v without release: %+v", time.Since(started), buffer)
	}

	if err := tg.Node.Signal(releases, out.ReleasePoint); err != nil {
		t.Fatal(err)
	}
	if !readable(t, out.ReleaseFD, time.Second) {
		t.Fatal("release eventfd silent")
	}
	if err := tg.Released(out.Buffer); err != nil {
		t.Fatal(err)
	}
	if buffer.State != buffers.Available || readable(t, out.ReleaseFD, 0) {
		t.Fatalf("after release: %+v", buffer)
	}
}

func TestGPUTargetTransparent(t *testing.T) {
	cfg := gpuConfig(t)
	cfg.Transparent = true
	tg := newGPUTarget(t, cfg, 16, 16)
	out := draw(t, tg, fill(color.NRGBA{255, 0, 0, 128}, 4, 4))
	got := pixel(t, tg, out.Buffer, 1, 1)
	if out.FourCC != vkdevice.ARGB8888 || got.A != 128 || got.R != 128 || got.G != 0 {
		t.Fatalf("fourcc %#x pixel %v", out.FourCC, got)
	}
}

// Releases arrive in any order; a released buffer is drawn again without a new
// import, and an old release point never frees a newer commit.
func TestGPUTargetReleaseOrder(t *testing.T) {
	tg := newGPUTarget(t, gpuConfig(t), 16, 16)
	first := []Output{draw(t, tg, fill(red, 16, 16)), draw(t, tg, fill(green, 16, 16)), draw(t, tg, fill(blue, 16, 16))}
	if first[0].Buffer == first[1].Buffer || first[1].Buffer == first[2].Buffer || first[0].Buffer == first[2].Buffer {
		t.Fatalf("buffers %d %d %d", first[0].Buffer, first[1].Buffer, first[2].Buffer)
	}
	noFrame(t, tg)

	release(t, tg, first[1])
	again := draw(t, tg, fill(red, 16, 16))
	if again.Buffer != first[1].Buffer || again.NewBuffer || again.NewTimelines || again.Release.FD != -1 ||
		again.ReleaseFD != first[1].ReleaseFD || again.Planes[0].FD != first[1].Planes[0].FD ||
		again.AcquirePoint <= first[2].ReleasePoint || again.ReleasePoint <= again.AcquirePoint {
		t.Fatalf("reuse: %+v", again)
	}
	if got := pixel(t, tg, again.Buffer, 0, 0); got != red {
		t.Fatalf("reused pixel %v", got)
	}
	if got := pixel(t, tg, first[0].Buffer, 0, 0); got != red {
		t.Fatalf("buffer held by the compositor changed: %v", got)
	}
	noFrame(t, tg)

	slot := tg.Slots[again.Buffer]
	if err := tg.release(slot, first[1].ReleasePoint); err != nil {
		t.Fatal(err)
	}
	var one = [8]byte{1}
	if _, err := unix.Write(again.ReleaseFD, one[:]); err != nil {
		t.Fatal(err)
	}
	if err := tg.Released(again.Buffer); err != nil {
		t.Fatal(err)
	}
	if slot.Buffer.State != buffers.CompositorOwned || readable(t, again.ReleaseFD, 0) {
		t.Fatalf("stale release: %+v", slot.Buffer)
	}
	noFrame(t, tg)
	if err := tg.Released(999); err != nil {
		t.Fatal(err)
	}

	release(t, tg, first[2])
	release(t, tg, first[0])
	a, b := draw(t, tg, fill(green, 16, 16)), draw(t, tg, fill(blue, 16, 16))
	if a.Buffer != first[0].Buffer || b.Buffer != first[2].Buffer {
		t.Fatalf("reused %d, %d", a.Buffer, b.Buffer)
	}
	if pixel(t, tg, a.Buffer, 0, 0) != green || pixel(t, tg, b.Buffer, 0, 0) != blue {
		t.Fatal("wrong pixels after out of order release")
	}
}

// A compositor releasing at once may outrun the GPU: the release wait is then
// held until the previous submission is done, and every frame still lands.
func TestGPUTargetImmediateRelease(t *testing.T) {
	tg := newGPUTarget(t, gpuConfig(t), 1024, 1024)
	cmds := [][]layout.Command{fill(red, 1024, 1024), fill(green, 1024, 1024), fill(blue, 1024, 1024)}
	colors := []color.NRGBA{red, green, blue}
	deferred := 0
	for i := range 120 {
		out := draw(t, tg, cmds[i%3])
		release(t, tg, out)
		slot := tg.Slots[out.Buffer]
		if slot.PendingWait != nil {
			deferred++
		}
		if i%10 == 9 {
			if got := pixel(t, tg, out.Buffer, 1023, 1023); got != colors[i%3] {
				t.Fatalf("frame %d pixel %v", i, got)
			}
		}
	}
	t.Logf("release waits deferred: %d of 120", deferred)
	if len(tg.Slots) != 3 {
		t.Fatalf("slots %d", len(tg.Slots))
	}
}

// A deferred release wait is installed by a later Draw, once the frame is done.
func TestGPUTargetInstallsPendingWait(t *testing.T) {
	tg := newGPUTarget(t, gpuConfig(t), 16, 16)
	outs := []Output{draw(t, tg, fill(red, 16, 16)), draw(t, tg, fill(red, 16, 16)), draw(t, tg, fill(red, 16, 16))}
	waitFrames(t, tg)
	// Put the first buffer in the state release leaves it in while its frame
	// still runs: point signaled, wait imported but not installed.
	slot := tg.Slots[outs[0].Buffer]
	if err := tg.Node.Signal(slot.ReleaseHandle, outs[0].ReleasePoint); err != nil {
		t.Fatal(err)
	}
	if err := tg.Pool.Signal(slot.Buffer, outs[0].ReleasePoint); err != nil {
		t.Fatal(err)
	}
	fd, err := tg.Node.ReleaseFence(slot.ReleaseHandle, outs[0].ReleasePoint)
	if err != nil {
		t.Fatal(err)
	}
	wait, err := tg.acquireWait(slot)
	if err != nil {
		t.Fatal(err)
	}
	if err := wait.ImportTemporary(fd); err != nil {
		t.Fatal(err)
	}
	slot.PendingWait = wait
	out := draw(t, tg, fill(green, 16, 16))
	if out.Buffer != outs[0].Buffer || slot.PendingWait != nil || slot.Wait != wait || !slot.WaitInFlight {
		t.Fatalf("buffer %d slot %+v", out.Buffer, slot)
	}
	if got := pixel(t, tg, out.Buffer, 0, 0); got != green {
		t.Fatalf("pixel %v", got)
	}
}

// The next drawing of a released image waits on its release semaphore. That
// shows when Vulkan itself signaled the semaphore: validation, which does not
// follow imported payloads, then rejects a second signal unless the frame
// consumed the first.
func TestGPUTargetDrawConsumesReleaseWait(t *testing.T) {
	tg := newGPUTarget(t, gpuConfig(t), 16, 16)
	if tg.Device.Validation == nil {
		t.Skip("needs the Vulkan validation layer VK_LAYER_KHRONOS_validation")
	}
	outs := []Output{draw(t, tg, fill(red, 16, 16)), draw(t, tg, fill(red, 16, 16)), draw(t, tg, fill(red, 16, 16))}
	waitFrames(t, tg)
	release(t, tg, outs[0])
	slot := tg.Slots[outs[0].Buffer]
	if slot.Wait == nil || slot.WaitInFlight {
		t.Fatalf("no release wait installed: %+v", slot)
	}
	signaled, err := tg.Device.NewBinaryFence(false)
	if err != nil {
		t.Fatal(err)
	}
	if err := tg.Device.SubmitEmpty(signaled, nil); err != nil {
		t.Fatal(err)
	}
	slot.Wait.Close()
	slot.Wait = signaled
	draw(t, tg, fill(green, 16, 16))
	waitFrames(t, tg)
	if err := tg.Device.SubmitEmpty(signaled, nil); err != nil {
		t.Fatal(err)
	}
	if messages := tg.Device.Validation.Messages(); len(messages) > 0 {
		t.Fatalf("the drawing did not wait: %v", messages)
	}
	if err := tg.Device.SubmitEmpty(nil, signaled); err != nil {
		t.Fatal(err)
	}
}

func retiredIDs(out Output) []uint64 {
	var ids []uint64
	for _, r := range out.Retired {
		ids = append(ids, r.Buffer)
	}
	slices.Sort(ids)
	return ids
}

// Old images live until the compositor releases them; each imported one is
// reported once, and its eventfd closes at the following Draw.
func TestGPUTargetResizeWithBuffersInFlight(t *testing.T) {
	tg := newGPUTarget(t, gpuConfig(t), 16, 16)
	a, b := draw(t, tg, fill(red, 16, 16)), draw(t, tg, fill(green, 16, 16))
	waitFrames(t, tg)
	tg.Resize(48, 24)
	c := draw(t, tg, fill(blue, 48, 24))
	if c.Width != 48 || c.Height != 24 || !c.NewBuffer || c.Buffer == a.Buffer || c.Buffer == b.Buffer || len(c.Retired) != 0 {
		t.Fatalf("after resize: %+v", c)
	}
	// The third image was never presented: dropped without a report.
	if len(tg.Slots) != 5 || len(tg.retiredPipelines) != 1 {
		t.Fatalf("slots %d, old pipelines %d", len(tg.Slots), len(tg.retiredPipelines))
	}
	if got := pixel(t, tg, a.Buffer, 15, 15); got != red {
		t.Fatalf("image held by the compositor changed: %v", got)
	}

	release(t, tg, a)
	if len(tg.Slots) != 4 || len(tg.retiredPipelines) != 1 {
		t.Fatalf("after one release: slots %d, old pipelines %d", len(tg.Slots), len(tg.retiredPipelines))
	}
	if err := tg.Released(a.Buffer); err != nil {
		t.Fatal(err)
	}
	d := draw(t, tg, fill(red, 48, 24))
	if !slices.Equal(retiredIDs(d), []uint64{a.Buffer}) || d.Retired[0].ReleaseFD != a.ReleaseFD {
		t.Fatalf("retired %+v", d.Retired)
	}
	if _, err := unix.FcntlInt(uintptr(a.ReleaseFD), unix.F_GETFD, 0); err != nil {
		t.Fatalf("retired eventfd closed before the next Draw: %v", err)
	}
	before := openFDs(t)
	e := draw(t, tg, fill(green, 48, 24))
	if len(e.Retired) != 0 || openFDs(t) != before-1 {
		t.Fatalf("retired %+v, descriptors %d -> %d", e.Retired, before, openFDs(t))
	}

	release(t, tg, b)
	if len(tg.Slots) != 3 || len(tg.retiredPipelines) != 0 {
		t.Fatalf("slots %d, old pipelines %d", len(tg.Slots), len(tg.retiredPipelines))
	}
	release(t, tg, c)
	f := draw(t, tg, fill(blue, 48, 24))
	if !slices.Equal(retiredIDs(f), []uint64{b.Buffer}) || f.Buffer != c.Buffer || pixel(t, tg, f.Buffer, 47, 23) != blue {
		t.Fatalf("current generation: %+v", f)
	}
}

// Resizing right after a submission, with no release at all, many times.
func TestGPUTargetRepeatedResize(t *testing.T) {
	tg := newGPUTarget(t, gpuConfig(t), 8, 8)
	var outs []Output
	for i := range int32(6) {
		tg.Resize(8+i, 8+2*i)
		out := draw(t, tg, fill(red, 100, 100))
		if out.Width != 8+i || out.Height != 8+2*i || pixel(t, tg, out.Buffer, int(7+i), int(7+2*i)) != red {
			t.Fatalf("resize %d: %+v", i, out)
		}
		outs = append(outs, out)
	}
	// One held image per old generation, and the current three.
	if len(tg.Slots) != 8 || len(tg.retiredPipelines) != 5 {
		t.Fatalf("slots %d, old pipelines %d", len(tg.Slots), len(tg.retiredPipelines))
	}
	// Releases of old generations while their last frame may still run.
	for _, out := range outs[:3] {
		release(t, tg, out)
	}
	waitFrames(t, tg)
	draw(t, tg, fill(green, 100, 100))
	if len(tg.Slots) != 5 || len(tg.retiredPipelines) != 2 {
		t.Fatalf("slots %d, old pipelines %d", len(tg.Slots), len(tg.retiredPipelines))
	}
}

// Close frees everything with images held, retired and unreported; newGPUTarget
// checks descriptors and validation.
func TestGPUTargetCloseInFlight(t *testing.T) {
	tg := newGPUTarget(t, gpuConfig(t), 16, 16)
	a := draw(t, tg, fill(red, 16, 16))
	draw(t, tg, fill(green, 16, 16))
	tg.Resize(32, 32)
	c := draw(t, tg, fill(blue, 32, 32))
	release(t, tg, a) // retired, never reported
	tg.Resize(24, 24)
	draw(t, tg, fill(blue, 24, 24))
	release(t, tg, c)
	if err := tg.Close(); err != nil {
		t.Fatal(err)
	}
	if err := tg.Close(); err != nil {
		t.Fatalf("second Close: %v", err)
	}
	var out Output
	if ok, err := tg.Draw(fill(red, 4, 4), 1, &out); ok || err == nil || !strings.Contains(err.Error(), "closed") {
		t.Fatalf("Draw after Close: %v %v", ok, err)
	}
	if err := tg.Released(a.Buffer); err != nil {
		t.Fatalf("Released after Close: %v", err)
	}
	if _, err := tg.Readback(a.Buffer); err == nil {
		t.Fatal("readback after Close")
	}
}
