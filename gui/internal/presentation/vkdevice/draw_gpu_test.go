//go:build linux

package vkdevice

import (
	"bytes"
	"image"
	"image/color"
	"math/bits"
	"strings"
	"testing"
	"time"
	"unsafe"

	"bnema.dev/libnefer/gui/internal/text"
	"bnema.dev/purego-vulkan/vulkan"
	"golang.org/x/sys/unix"
)

// canvas is one render target with everything needed to draw and read it back.
type canvas struct {
	d     *Device
	w, h  int32
	img   *Image
	pipe  *Pipeline
	frame *Frame
	drawn bool
}

func newCanvas(t *testing.T, d *Device, w, h int32, modifier uint64) *canvas {
	t.Helper()
	c := &canvas{d: d, w: w, h: h}
	var err error
	// Registered after openGPU's cleanup, so it runs before the device closes.
	t.Cleanup(func() {
		c.frame.Close()
		c.pipe.Close()
		c.img.Close()
	})
	if c.img, err = d.AllocateImage(w, h, Modifier{DRMFormat: ARGB8888, Value: modifier}); err != nil {
		t.Fatal(err)
	}
	if c.pipe, err = d.NewListPipeline(w, h); err != nil {
		t.Fatal(err)
	}
	if c.frame, err = d.NewFrame(c.img); err != nil {
		t.Fatal(err)
	}
	if c.frame.Readback, err = d.NewReadback(w, h); err != nil {
		t.Fatal(err)
	}
	return c
}

// waitFrame is Frame.Wait with a deadline.
func waitFrame(t *testing.T, f *Frame) {
	t.Helper()
	if !f.submitted {
		return
	}
	if err := vulkan.Check(f.device.Dispatch.WaitForFences(f.device.Logical, 1, &f.Done, 1, uint64(5*time.Second))); err != nil {
		t.Fatalf("frame fence: %v", err)
	}
	if ready, err := f.Ready(); !ready || err != nil {
		t.Fatalf("frame not done in time: %v %v", ready, err)
	}
}

// await fails when the sync_file does not signal in time, and closes it.
func await(t *testing.T, fd int) {
	t.Helper()
	if fd < 0 { // already signaled at export
		return
	}
	defer func() { _ = unix.Close(fd) }()
	fds := []unix.PollFd{{Fd: int32(fd), Events: unix.POLLIN}}
	for {
		n, err := unix.Poll(fds, 5000)
		if err == unix.EINTR {
			continue
		}
		if err != nil || n != 1 {
			t.Fatalf("acquire fence did not signal: n=%d err=%v", n, err)
		}
		return
	}
}

func (c *canvas) submit(t *testing.T, wait *BinaryFence, instances []Instance, uploads []text.Upload, batches []Batch) {
	t.Helper()
	if err := c.frame.RecordList(c.img, c.pipe, c.w, c.h, instances, uploads, batches, !c.drawn, true); err != nil {
		t.Fatal(err)
	}
	if err := c.frame.Submit(wait); err != nil {
		t.Fatal(err)
	}
	c.drawn = true
	fd, err := c.frame.ExportSignal()
	if err != nil {
		t.Fatal(err)
	}
	await(t, fd)
	waitFrame(t, c.frame)
}

// pixels returns the last drawing in RGBA order, premultiplied as drawn.
func (c *canvas) pixels(t *testing.T) *image.NRGBA {
	t.Helper()
	out, err := c.frame.Readback.Copy()
	if err != nil {
		t.Fatal(err)
	}
	SwizzleBGRA(out)
	return out
}

func (c *canvas) draw(t *testing.T, instances []Instance, uploads []text.Upload, batches []Batch) *image.NRGBA {
	t.Helper()
	c.submit(t, nil, instances, uploads, batches)
	return c.pixels(t)
}

func quad(x, y, w, h float32, r, g, b, a float32) Instance {
	return Instance{Bounds: [4]float32{x, y, w, h}, Clip: [4]float32{0, 0, 1e5, 1e5}, Color: [4]float32{r, g, b, a}}
}

func run(n int) []Batch { return []Batch{{Count: uint32(n)}} }

func expect(t *testing.T, img *image.NRGBA, x, y int, want color.NRGBA, tolerance int) {
	t.Helper()
	got := img.NRGBAAt(x, y)
	near := func(a, b uint8) bool { return int(a)-int(b) <= tolerance && int(b)-int(a) <= tolerance }
	if !near(got.R, want.R) || !near(got.G, want.G) || !near(got.B, want.B) || !near(got.A, want.A) {
		t.Errorf("pixel (%d,%d) = %v, want %v ±%d", x, y, got, want, tolerance)
	}
}

var (
	clear0 = color.NRGBA{}
	red    = color.NRGBA{255, 0, 0, 255}
	green  = color.NRGBA{0, 255, 0, 255}
	blue   = color.NRGBA{0, 0, 255, 255}
	white  = color.NRGBA{255, 255, 255, 255}
)

func TestGPUDrawScene(t *testing.T) {
	d := openGPU(t)
	c := newCanvas(t, d, 64, 48, exportableModifiers(t, d)[0])
	clipped := quad(32, 0, 16, 16, 0, 0, 1, 1)
	clipped.Clip = [4]float32{36, 4, 4, 4}
	rounded := quad(0, 24, 24, 24, 1, 1, 1, 1)
	rounded.Radii = [4]float32{12, 0, 0, 0} // top left only
	border := quad(40, 24, 20, 20, 1, 1, 1, 1)
	border.KindLayer[0] = 2
	border.Widths = [4]float32{4, 4, 4, 4}
	border.Sides = [4][4]float32{{1, 0, 0, 1}, {0, 1, 0, 1}, {0, 0, 1, 1}, {1, 1, 1, 1}}
	scene := []Instance{
		quad(0, 0, 16, 16, 1, 0, 0, 1),
		quad(8, 8, 16, 16, 0, 1, 0, 0.5), // blended over red and over nothing
		clipped, rounded, border,
	}
	img := c.draw(t, scene, nil, run(len(scene)))
	expect(t, img, 0, 0, red, 0)
	expect(t, img, 7, 15, red, 0)
	expect(t, img, 16, 0, clear0, 0)
	expect(t, img, 12, 12, color.NRGBA{127, 128, 0, 255}, 1)
	expect(t, img, 20, 20, color.NRGBA{0, 128, 0, 128}, 1)
	expect(t, img, 36, 4, blue, 0)
	expect(t, img, 39, 7, blue, 0)
	expect(t, img, 35, 4, clear0, 0)
	expect(t, img, 40, 7, clear0, 0)
	expect(t, img, 0, 24, clear0, 0) // rounded corner
	expect(t, img, 23, 24, white, 0) // square corner
	expect(t, img, 0, 47, white, 0)
	expect(t, img, 50, 25, red, 0)    // top side
	expect(t, img, 58, 34, green, 0)  // right side
	expect(t, img, 50, 42, blue, 0)   // bottom side
	expect(t, img, 41, 34, white, 0)  // left side
	expect(t, img, 50, 34, clear0, 0) // hole
	// The next frame starts from a cleared image.
	img = c.draw(t, scene[:1], nil, run(1))
	expect(t, img, 0, 0, red, 0)
	expect(t, img, 20, 20, clear0, 0)
	img = c.draw(t, nil, nil, nil)
	expect(t, img, 0, 0, clear0, 0)
}

func TestGPUDrawExtremeSizes(t *testing.T) {
	d := openGPU(t)
	modifier := exportableModifiers(t, d)[0]
	large := int32(d.imageDimension)
	for _, size := range [][2]int32{{1, 1}, {large, 2}, {2, large}} {
		c := newCanvas(t, d, size[0], size[1], modifier)
		w, h := float32(size[0]), float32(size[1])
		img := c.draw(t, []Instance{quad(0, 0, w, h, 1, 0, 0, 1), quad(w-1, h-1, 1, 1, 0, 0, 1, 1)}, nil, run(2))
		expect(t, img, int(size[0])-1, int(size[1])-1, blue, 0)
		if size[0]*size[1] > 1 {
			expect(t, img, 0, 0, red, 0)
		}
	}
}

// importImage builds a second image on the exported DMA-BUF from nothing but
// what a compositor receives: descriptor, size, modifier, offset and stride.
func importImage(t *testing.T, d *Device, src *Image, w, h int32) *Image {
	t.Helper()
	img := &Image{device: d, FD: -1}
	t.Cleanup(img.Close)
	plane := vulkan.SubresourceLayout{Offset: vulkan.DeviceSize(src.Offset), RowPitch: vulkan.DeviceSize(src.Stride)}
	explicit := vulkan.ImageDrmFormatModifierExplicitCreateInfoEXT{SType: vulkan.StructureTypeImageDRMFormatModifierExplicitCreateInfoEXT, DrmFormatModifier: src.Modifier, DrmFormatModifierPlaneCount: 1, PlaneLayouts: &plane}
	external := vulkan.ExternalMemoryImageCreateInfo{SType: vulkan.StructureTypeExternalMemoryImageCreateInfo, Next: unsafe.Pointer(&explicit), HandleTypes: vulkan.ExternalMemoryHandleTypeDMABUFBitEXT}
	ci := vulkan.ImageCreateInfo{SType: vulkan.StructureTypeImageCreateInfo, Next: unsafe.Pointer(&external), ImageType: vulkan.ImageType2d, Format: vulkan.FormatB8g8r8a8Unorm, Extent: vulkan.Extent3D{Width: uint32(w), Height: uint32(h), Depth: 1}, MipLevels: 1, ArrayLayers: 1, Samples: vulkan.SampleCount1Bit, Tiling: vulkan.ImageTilingDRMFormatModifierEXT, Usage: vulkan.ImageUsageColorAttachmentBit | vulkan.ImageUsageTransferSrcBit, SharingMode: vulkan.SharingModeExclusive, InitialLayout: vulkan.ImageLayoutUndefined}
	if err := vulkan.Check(d.Dispatch.CreateImage(d.Logical, &ci, nil, &img.Image)); err != nil {
		t.Fatal(err)
	}
	fd, err := unix.Dup(src.FD)
	if err != nil {
		t.Fatal(err)
	}
	fdProps := vulkan.MemoryFdPropertiesKHR{SType: vulkan.StructureTypeMemoryFDPropertiesKHR}
	if err := vulkan.Check(d.Dispatch.GetMemoryFdPropertiesKHR(d.Logical, vulkan.ExternalMemoryHandleTypeDMABUFBitEXT, int32(fd), &fdProps)); err != nil {
		_ = unix.Close(fd)
		t.Fatal(err)
	}
	var reqs vulkan.MemoryRequirements
	d.Dispatch.GetImageMemoryRequirements(d.Logical, img.Image, &reqs)
	types := reqs.MemoryTypeBits & fdProps.MemoryTypeBits
	if types == 0 {
		_ = unix.Close(fd)
		t.Fatal("no memory type imports the DMA-BUF")
	}
	dedicated := vulkan.MemoryDedicatedAllocateInfo{SType: vulkan.StructureTypeMemoryDedicatedAllocateInfo, Image: img.Image}
	imported := vulkan.ImportMemoryFdInfoKHR{SType: vulkan.StructureTypeImportMemoryFDInfoKHR, Next: unsafe.Pointer(&dedicated), HandleType: vulkan.ExternalMemoryHandleTypeDMABUFBitEXT, Fd: int32(fd)}
	allocate := vulkan.MemoryAllocateInfo{SType: vulkan.StructureTypeMemoryAllocateInfo, Next: unsafe.Pointer(&imported), AllocationSize: reqs.Size, MemoryTypeIndex: uint32(bits.TrailingZeros32(types))}
	if err := vulkan.Check(d.Dispatch.AllocateMemory(d.Logical, &allocate, nil, &img.Memory)); err != nil {
		_ = unix.Close(fd) // a successful import owns the descriptor
		t.Fatal(err)
	}
	if err := vulkan.Check(d.Dispatch.BindImageMemory(d.Logical, img.Image, img.Memory, 0)); err != nil {
		t.Fatal(err)
	}
	return img
}

// readImport copies an imported image back, as its consumer would sample it.
func readImport(t *testing.T, d *Device, img *Image, w, h int32) *image.NRGBA {
	t.Helper()
	f, err := d.NewFrame(img)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if f.Readback, err = d.NewReadback(w, h); err != nil {
		t.Fatal(err)
	}
	begin := vulkan.CommandBufferBeginInfo{SType: vulkan.StructureTypeCommandBufferBeginInfo, Flags: vulkan.CommandBufferUsageOneTimeSubmitBit}
	if err := vulkan.Check(d.Dispatch.BeginCommandBuffer(f.Commands, &begin)); err != nil {
		t.Fatal(err)
	}
	barrier := vulkan.ImageMemoryBarrier2{SType: vulkan.StructureTypeImageMemoryBarrier2, DstStageMask: vulkan.PipelineStage2TransferBit, DstAccessMask: vulkan.Access2TransferReadBit, OldLayout: vulkan.ImageLayoutGeneral, NewLayout: vulkan.ImageLayoutTransferSrcOptimal, SrcQueueFamilyIndex: ^uint32(1) /* external */, DstQueueFamilyIndex: d.QueueFamily, Image: img.Image, SubresourceRange: vulkan.ImageSubresourceRange{AspectMask: vulkan.ImageAspectColorBit, LevelCount: 1, LayerCount: 1}}
	dependency := vulkan.DependencyInfo{SType: vulkan.StructureTypeDependencyInfo, ImageMemoryBarrierCount: 1, ImageMemoryBarriers: &barrier}
	d.Dispatch.CmdPipelineBarrier2(f.Commands, &dependency)
	f.Readback.record(f.Commands, img.Image)
	if err := vulkan.Check(d.Dispatch.EndCommandBuffer(f.Commands)); err != nil {
		t.Fatal(err)
	}
	if err := f.Submit(nil); err != nil {
		t.Fatal(err)
	}
	waitFrame(t, f)
	out, err := f.Readback.Copy()
	if err != nil {
		t.Fatal(err)
	}
	SwizzleBGRA(out)
	return out
}

// The advertised modifier, offset and stride describe the exported pixels: an
// import built from them alone shows the drawing.
func TestGPUExportImportRoundTrip(t *testing.T) {
	d := openGPU(t)
	for _, modifier := range exportableModifiers(t, d) {
		for _, size := range [][2]int32{{37, 11}, {300, 200}} {
			w, h := size[0], size[1]
			c := newCanvas(t, d, w, h, modifier)
			fw, fh := float32(w), float32(h)
			c.submit(t, nil, []Instance{quad(0, 0, fw, fh, 1, 0, 0, 1), quad(fw-1, fh-1, 1, 1, 0, 0, 1, 1), quad(3, 5, 1, 1, 0, 1, 0, 1)}, nil, run(3))
			got := readImport(t, d, importImage(t, d, c.img, w, h), w, h)
			want := c.pixels(t)
			if !bytes.Equal(got.Pix, want.Pix) {
				t.Errorf("modifier %#x %v: imported pixels differ", modifier, size)
			}
			expect(t, got, 0, 0, red, 0)
			expect(t, got, 3, 5, green, 0)
			expect(t, got, int(w)-1, int(h)-1, blue, 0)
		}
	}
}

// glyph samples an atlas rectangle 1:1 at (x, y) in white.
func glyph(x, y float32, page int, r image.Rectangle) Instance {
	v := quad(x, y, float32(r.Dx()), float32(r.Dy()), 1, 1, 1, 1)
	v.KindLayer = [4]float32{1, float32(page)}
	v.UV = [4]float32{float32(r.Min.X) / AtlasSize, float32(r.Min.Y) / AtlasSize, float32(r.Max.X) / AtlasSize, float32(r.Max.Y) / AtlasSize}
	return v
}

func upload(page int, r image.Rectangle, value byte) text.Upload {
	b := make([]byte, r.Dx()*r.Dy())
	for i := range b {
		b[i] = value
	}
	return text.Upload{Page: page, Rect: r, Bytes: b}
}

func gray(v uint8) color.NRGBA { return color.NRGBA{v, v, v, v} }

// Uploads reach their page and rectangle, later ones replace only what they
// cover, and growing staging and instance buffers keeps both right.
func TestGPUAtlasUpdates(t *testing.T) {
	d := openGPU(t)
	c := newCanvas(t, d, 64, 16, exportableModifiers(t, d)[0])
	a := image.Rect(0, 0, 4, 4)
	b := image.Rect(AtlasSize-4, AtlasSize-4, AtlasSize, AtlasSize)

	// Uploads in the very first frame must survive the initial clear.
	img := c.draw(t, []Instance{glyph(0, 0, 0, a)}, []text.Upload{upload(0, a, 200)}, run(1))
	expect(t, img, 0, 0, gray(200), 0)
	expect(t, img, 3, 3, gray(200), 0)

	// Further pages, and a larger staging buffer. Untouched texels stay.
	big := image.Rect(8, 8, 264, 264)
	scene := []Instance{glyph(0, 0, 0, a), glyph(8, 0, 1, b), glyph(16, 0, AtlasPages-1, a), glyph(24, 0, 0, image.Rect(8, 8, 12, 12)), glyph(32, 0, 2, a)}
	img = c.draw(t, scene, []text.Upload{upload(1, b, 90), upload(AtlasPages-1, a, 30), upload(0, big, 120)}, run(len(scene)))
	expect(t, img, 0, 0, gray(200), 0)
	expect(t, img, 8, 0, gray(90), 0)
	expect(t, img, 16, 0, gray(30), 0)
	expect(t, img, 24, 0, gray(120), 0)
	expect(t, img, 32, 0, gray(0), 0) // never uploaded: cleared

	// Replace part of one glyph only; grow the instance buffer meanwhile.
	for i := 0; i < 8; i++ {
		scene = append(scene, glyph(float32(4*i), 8, 0, a))
	}
	img = c.draw(t, scene, []text.Upload{upload(0, image.Rect(0, 0, 2, 4), 10)}, run(len(scene)))
	expect(t, img, 0, 0, gray(10), 0)
	expect(t, img, 2, 0, gray(200), 0)
	expect(t, img, 28, 8, gray(10), 0)
	expect(t, img, 8, 0, gray(90), 0)
}

func solid(w, h int, c color.NRGBA) *image.NRGBA {
	img := image.NewNRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			img.SetNRGBA(x, y, c)
		}
	}
	return img
}

// pictures draws each source at its own pixel of an 8 wide grid.
func pictures(sources []image.Image) ([]Instance, []Batch) {
	var instances []Instance
	var batches []Batch
	for i, src := range sources {
		v := quad(float32(i%8), float32(i/8), 1, 1, 1, 1, 1, 1)
		v.KindLayer[0] = 6
		v.UV = [4]float32{0, 0, 1, 1}
		instances = append(instances, v)
		batches = append(batches, Batch{First: uint32(i), Count: 1, Source: src})
	}
	return instances, batches
}

// Image sources of any layout are uploaded from their bounds, converted to
// straight alpha and premultiplied by the shader.
func TestGPUImageConversion(t *testing.T) {
	d := openGPU(t)
	c := newCanvas(t, d, 16, 16, exportableModifiers(t, d)[0])
	whole := solid(8, 8, red)
	whole.SetNRGBA(4, 4, green)
	whole.SetNRGBA(5, 4, blue)
	sub := whole.SubImage(image.Rect(4, 4, 6, 5))
	premultiplied := image.NewRGBA(image.Rect(0, 0, 1, 1))
	premultiplied.SetRGBA(0, 0, color.RGBA{128, 0, 0, 128})
	half := solid(1, 1, color.NRGBA{255, 255, 255, 128})
	at := func(x, y, w, h float32) Instance {
		v := quad(x, y, w, h, 1, 1, 1, 1)
		v.KindLayer[0] = 6
		v.UV = [4]float32{0, 0, 1, 1}
		return v
	}
	instances := []Instance{at(0, 0, 2, 1), at(4, 0, 1, 1), at(6, 0, 1, 1)}
	batches := []Batch{{First: 0, Count: 1, Source: sub}, {First: 1, Count: 1, Source: premultiplied}, {First: 2, Count: 1, Source: half}}
	img := c.draw(t, instances, nil, batches)
	expect(t, img, 0, 0, green, 0)
	expect(t, img, 1, 0, blue, 0)
	expect(t, img, 4, 0, color.NRGBA{128, 0, 0, 128}, 1)
	expect(t, img, 6, 0, color.NRGBA{128, 128, 128, 128}, 1)
}

// The cache keeps textures between frames, evicts the least recently used one
// when full and uploads it again when it returns.
func TestGPUImageCacheKeepsAndEvicts(t *testing.T) {
	d := openGPU(t)
	c := newCanvas(t, d, 8, 9, exportableModifiers(t, d)[0])
	shade := func(i int) color.NRGBA { return color.NRGBA{uint8(i * 3), uint8(255 - i*3), 7, 255} }
	sources := make([]image.Image, maxImageTextures)
	for i := range sources {
		sources[i] = solid(1, 1, shade(i))
	}
	check := func(img *image.NRGBA, first, n int) {
		t.Helper()
		for i := 0; i < n; i++ {
			expect(t, img, i%8, i/8, shade(first+i), 0)
		}
	}
	texture := func(src image.Image) *gpuImage { return d.images.textures[d.images.policy.entries[src]] }

	instances, batches := pictures(sources)
	check(c.draw(t, instances, nil, batches), 0, maxImageTextures)
	kept := texture(sources[1])
	oldest := texture(sources[0])

	// Everything but the first is used again: the first becomes the oldest.
	instances, batches = pictures(sources[1:])
	check(c.draw(t, instances, nil, batches), 1, maxImageTextures-1)
	if texture(sources[1]) != kept || texture(sources[0]) != oldest {
		t.Fatal("cached textures were replaced")
	}

	fresh := solid(1, 1, white)
	instances, batches = pictures([]image.Image{fresh})
	expect(t, c.draw(t, instances, nil, batches), 0, 0, white, 0)
	if d.images.policy.entries[sources[0]] != nil || texture(sources[1]) != kept || len(d.images.textures) != maxImageTextures {
		t.Fatalf("eviction: oldest kept=%v textures=%d", d.images.policy.entries[sources[0]] != nil, len(d.images.textures))
	}

	instances, batches = pictures(sources[:2])
	check(c.draw(t, instances, nil, batches), 0, 2)
	if len(d.images.textures) != maxImageTextures {
		t.Fatalf("textures = %d", len(d.images.textures))
	}
}

type uncomparable struct {
	*image.NRGBA
	_ []byte
}

// A refused frame leaves the cache and the frame slot as they were.
func TestGPURefusedFrameIsUndone(t *testing.T) {
	d := openGPU(t)
	c := newCanvas(t, d, 8, 9, exportableModifiers(t, d)[0])
	one := []Instance{quad(0, 0, 1, 1, 1, 0, 0, 1)}
	c.draw(t, one, nil, run(1))
	tooMany := make([]image.Image, maxImageTextures+1)
	for i := range tooMany {
		tooMany[i] = solid(1, 1, red)
	}
	many, manyBatches := pictures(tooMany)
	wide, wideBatches := pictures([]image.Image{image.NewNRGBA(image.Rect(0, 0, d.imageDimension+1, 1))})
	odd, oddBatches := pictures([]image.Image{uncomparable{NRGBA: solid(1, 1, red)}})
	pair, pairBatches := pictures([]image.Image{solid(1, 1, green), solid(1, 1, blue)})
	outOfRange := append([]Batch(nil), pairBatches...)
	outOfRange[1].First = 2
	empty := append([]Batch(nil), pairBatches...)
	empty[1].Count = 0
	for _, tc := range []struct {
		name, want string
		instances  []Instance
		uploads    []text.Upload
		batches    []Batch
	}{
		{"too many images", "budget", many, nil, manyBatches},
		{"image over the device limit", "invalid dimensions", wide, nil, wideBatches},
		{"uncomparable image", "comparable", odd, nil, oddBatches},
		{"batch out of range", "batch range", pair, nil, outOfRange},
		{"empty batch", "batch range", pair, nil, empty},
		{"upload outside the atlas", "atlas upload", one, []text.Upload{upload(AtlasPages, image.Rect(0, 0, 1, 1), 1)}, run(1)},
		{"short upload", "atlas upload", one, []text.Upload{{Rect: image.Rect(0, 0, 2, 2), Bytes: []byte{1}}}, run(1)},
	} {
		err := c.frame.RecordList(c.img, c.pipe, c.w, c.h, tc.instances, tc.uploads, tc.batches, false, true)
		if err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Fatalf("%s: %v", tc.name, err)
		}
		if len(d.images.textures) != 0 || len(d.images.policy.entries) != 0 || d.images.policy.bytes != 0 {
			t.Fatalf("%s: textures=%d entries=%d bytes=%d", tc.name, len(d.images.textures), len(d.images.policy.entries), d.images.policy.bytes)
		}
		expect(t, c.draw(t, one, nil, run(1)), 0, 0, red, 0)
	}
	if err := c.frame.RecordList(c.img, nil, c.w, c.h, one, nil, run(1), false, true); err == nil {
		t.Fatal("recorded without a pipeline")
	}
}

// A refused batch is found before recording starts: the command buffer is left
// as it was and the next frame draws.
func TestGPURefusedBatchRecordsNothing(t *testing.T) {
	d := openGPU(t)
	requireValidation(t, d)
	c := newCanvas(t, d, 8, 8, exportableModifiers(t, d)[0])
	one := []Instance{quad(0, 0, 8, 8, 1, 0, 0, 1)}
	if err := c.frame.RecordList(c.img, c.pipe, c.w, c.h, one, nil, run(2), true, true); err == nil || !strings.Contains(err.Error(), "batch range") {
		t.Fatalf("refused batch: %v", err)
	}
	// Only the layer knows the state of a command buffer: ending one that is
	// not recording is the error expected here.
	_ = d.Dispatch.EndCommandBuffer(c.frame.Commands)
	messages := d.Validation.Messages()
	if len(messages) != 1 || !strings.Contains(messages[0], "VUID-vkEndCommandBuffer-commandBuffer-00059") {
		t.Fatalf("command buffer left recording: %v", messages)
	}
	d.Validation.mu.Lock()
	d.Validation.errors = nil
	d.Validation.mu.Unlock()
	expect(t, c.draw(t, one, nil, run(1)), 7, 7, red, 0)
}

// A recorded but never submitted frame releases its new textures on Close.
func TestGPUCloseUnsubmittedFrame(t *testing.T) {
	d := openGPU(t)
	c := newCanvas(t, d, 8, 8, exportableModifiers(t, d)[0])
	instances, batches := pictures([]image.Image{solid(1, 1, red)})
	if err := c.frame.RecordList(c.img, c.pipe, c.w, c.h, instances, nil, batches, true, false); err != nil {
		t.Fatal(err)
	}
	c.frame.Close()
	c.frame.Close()
	if len(d.images.textures) != 0 || len(d.images.policy.entries) != 0 {
		t.Fatalf("textures=%d entries=%d", len(d.images.textures), len(d.images.policy.entries))
	}
}

// A frame can be reused whether or not its signal was exported, and waits on an
// imported fence before drawing.
func TestGPUFrameSynchronisation(t *testing.T) {
	d := openGPU(t)
	c := newCanvas(t, d, 4, 4, exportableModifiers(t, d)[0])
	one := []Instance{quad(0, 0, 4, 4, 1, 0, 0, 1)}
	if ready, err := c.frame.Ready(); !ready || err != nil {
		t.Fatalf("new frame: %v %v", ready, err)
	}
	if err := c.frame.Wait(); err != nil {
		t.Fatal(err)
	}
	// Submitted without export: the signaled semaphore has to be replaced.
	for i := 0; i < 3; i++ {
		if err := c.frame.RecordList(c.img, c.pipe, c.w, c.h, one, nil, run(1), i == 0, true); err != nil {
			t.Fatal(err)
		}
		if err := c.frame.Submit(nil); err != nil {
			t.Fatal(err)
		}
		waitFrame(t, c.frame)
	}
	c.drawn = true
	signal, err := d.NewBinaryFence(true)
	if err != nil {
		t.Fatal(err)
	}
	defer signal.Close()
	wait, err := d.NewBinaryFence(false)
	if err != nil {
		t.Fatal(err)
	}
	defer wait.Close()
	for i := 0; i < 3; i++ {
		if err := d.SubmitEmpty(signal, nil); err != nil {
			t.Fatal(err)
		}
		fd, err := signal.Export()
		if err != nil {
			t.Fatal(err)
		}
		if err := wait.ImportTemporary(fd); err != nil {
			if fd >= 0 {
				_ = unix.Close(fd)
			}
			t.Fatal(err)
		}
		c.submit(t, wait, one, nil, run(1))
		expect(t, c.pixels(t), 3, 3, red, 0)
	}
}

// A descriptor that is no sync_file is refused and stays with the caller.
func TestGPUImportRefusesOtherDescriptor(t *testing.T) {
	d := openGPU(t)
	wait, err := d.NewBinaryFence(false)
	if err != nil {
		t.Fatal(err)
	}
	defer wait.Close()
	fd, err := unix.Eventfd(0, unix.EFD_CLOEXEC)
	if err != nil {
		t.Fatal(err)
	}
	if err := wait.ImportTemporary(fd); err == nil {
		t.Fatal("imported an eventfd as a sync_file")
	}
	if err := unix.Close(fd); err != nil {
		t.Fatalf("descriptor lost: %v", err)
	}
}
