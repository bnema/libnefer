//go:build linux

package vkdevice

import (
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"bnema.dev/purego-vulkan/vulkan"
	"golang.org/x/sys/unix"
)

func sysfsHex(t *testing.T, path string) uint32 {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	v, err := strconv.ParseUint(strings.TrimSpace(string(b)), 0, 32)
	if err != nil {
		t.Fatal(err)
	}
	return uint32(v)
}

// Every render node of the machine selects the Vulkan device behind it, whether
// the compositor names its render or its primary node.
func TestGPUDeviceMatchesNode(t *testing.T) {
	gpuNode(t)
	nodes, err := filepath.Glob("/dev/dri/renderD*")
	if err != nil || len(nodes) == 0 {
		t.Fatalf("render nodes %v: %v", nodes, err)
	}
	for _, node := range nodes {
		render := nodeIdentity(t, node)
		sys := filepath.Join("/sys/class/drm", filepath.Base(node), "device")
		mains := []Identity{render}
		// The primary node number comes from sysfs; the card is never opened.
		cards, err := filepath.Glob(filepath.Join(sys, "drm", "card*", "dev"))
		if err != nil {
			t.Fatal(err)
		}
		for _, card := range cards {
			b, err := os.ReadFile(card)
			if err != nil {
				t.Fatal(err)
			}
			var primary Identity
			if _, err := fmt.Sscanf(string(b), "%d:%d", &primary.Major, &primary.Minor); err != nil {
				t.Fatal(err)
			}
			mains = append(mains, primary)
		}
		for _, main := range mains {
			d, err := Open(main)
			if err != nil {
				t.Fatalf("%s as %+v: %v", node, main, err)
			}
			var props vulkan.PhysicalDeviceProperties2
			props.SType = vulkan.StructureTypePhysicalDeviceProperties2
			d.InstanceDispatch.GetPhysicalDeviceProperties2(d.Physical, &props)
			got := d.Render
			d.Close()
			if got != render {
				t.Errorf("%s as %+v: render node %+v, want %+v", node, main, got, render)
			}
			if v, dev := sysfsHex(t, sys+"/vendor"), sysfsHex(t, sys+"/device"); props.Properties.VendorID != v || props.Properties.DeviceID != dev {
				t.Errorf("%s: selected %#x:%#x, want %#x:%#x", node, props.Properties.VendorID, props.Properties.DeviceID, v, dev)
			}
		}
	}
}

func TestGPUDeviceUnknownNode(t *testing.T) {
	gpuNode(t)
	// Warm up: the loader keeps some descriptors after its first instance.
	openGPU(t)
	before := openFDs(t)
	got, err := Open(Identity{226, 250})
	if got != nil {
		got.Close()
	}
	if err == nil || !strings.Contains(err.Error(), "no Vulkan DRM device matches linux-dmabuf main_device 226:250") {
		t.Fatalf("unknown node: %v", err)
	}
	if after := openFDs(t); after != before {
		t.Fatalf("descriptors: %d before, %d after", before, after)
	}
}

// Every offered modifier exports a DMA-BUF whose plane layout fits the buffer.
func TestGPUImageExport(t *testing.T) {
	d := openGPU(t)
	large := int32(d.imageDimension)
	sizes := [][2]int32{{1, 1}, {37, 11}, {1920, 1080}, {large, 4}, {4, large}}
	for _, modifier := range exportableModifiers(t, d) {
		for _, size := range sizes {
			before := openFDs(t)
			img, err := d.AllocateImage(size[0], size[1], Modifier{DRMFormat: XRGB8888, Value: modifier})
			if err != nil {
				t.Fatalf("modifier %#x %v: %v", modifier, size, err)
			}
			length, err := unix.Seek(img.FD, 0, unix.SEEK_END)
			if err != nil {
				t.Fatal(err)
			}
			if img.Modifier != modifier || int64(img.Stride) < int64(size[0])*4 || int64(img.Offset)+int64(img.Stride)*int64(size[1]) > length {
				t.Errorf("modifier %#x %v: got modifier %#x offset %d stride %d length %d", modifier, size, img.Modifier, img.Offset, img.Stride, length)
			}
			img.Close()
			img.Close()
			if after := openFDs(t); img.FD != -1 || after != before {
				t.Fatalf("modifier %#x %v: fd %d, descriptors %d -> %d", modifier, size, img.FD, before, after)
			}
		}
	}
}

func TestGPUInvalidSizes(t *testing.T) {
	d := openGPU(t)
	for _, size := range [][2]int32{{0, 1}, {1, 0}, {-1, -1}} {
		if img, err := d.AllocateImage(size[0], size[1], Modifier{}); err == nil || img != nil {
			t.Errorf("image %v: %v %v", size, img, err)
		}
		if p, err := d.NewListPipeline(size[0], size[1]); err == nil || p != nil {
			t.Errorf("pipeline %v: %v %v", size, p, err)
		}
		if r, err := d.NewReadback(size[0], size[1]); err == nil || r != nil {
			t.Errorf("readback %v: %v %v", size, r, err)
		}
	}
}
