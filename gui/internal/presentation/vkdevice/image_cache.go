//go:build linux

package vkdevice

import (
	"fmt"
	"image"
	"image/draw"
	"math"
	"reflect"
	"unsafe"

	vi "bnema.dev/libnefer/gui/internal/image"
	"bnema.dev/purego-vulkan/vulkan"
)

type gpuImage struct {
	Image   vulkan.Image
	Memory  vulkan.DeviceMemory
	View    vulkan.ImageView
	Texture ImageTexture
}

type imageCache struct {
	device        *Device
	policy        *imageCachePolicy
	Layout        vulkan.DescriptorSetLayout
	Pool          vulkan.DescriptorPool
	Sampler       vulkan.Sampler
	fallback      *gpuImage
	fallbackReady bool
	sets          [imageDescriptorSlots]vulkan.DescriptorSet
	textures      map[*imageEntry]*gpuImage
	serial        uint64
	done          map[uint64]bool
	// inflight holds submitted frames whose image serial is not settled yet.
	// resolve polls them so an idle frame slot cannot stall completion.
	inflight map[*Frame]struct{}
	// batches is the backing store of resolve's result. The caller records it
	// before the next resolve and never retains it.
	batches []Batch
}

func (c *imageCache) Close() {
	if c == nil || c.device == nil {
		return
	}
	for _, t := range c.textures {
		c.destroy(t)
	}
	if c.fallback != nil {
		c.destroy(c.fallback)
		c.fallback = nil
	}
	d := c.device.Dispatch
	if c.Pool != 0 {
		d.DestroyDescriptorPool(c.device.Logical, c.Pool, nil)
		c.Pool = 0
	}
	if c.Layout != 0 {
		d.DestroyDescriptorSetLayout(c.device.Logical, c.Layout, nil)
		c.Layout = 0
	}
	if c.Sampler != 0 {
		d.DestroySampler(c.device.Logical, c.Sampler, nil)
		c.Sampler = 0
	}
}
func (c *imageCache) destroy(t *gpuImage) {
	d := c.device.Dispatch
	if t.View != 0 {
		d.DestroyImageView(c.device.Logical, t.View, nil)
	}
	if t.Image != 0 {
		d.DestroyImage(c.device.Logical, t.Image, nil)
	}
	if t.Memory != 0 {
		d.FreeMemory(c.device.Logical, t.Memory, nil)
	}
}
func (c *imageCache) dispose(entries []*imageEntry) {
	for _, e := range entries {
		if t := c.textures[e]; t != nil {
			c.destroy(t)
			delete(c.textures, e)
		}
	}
}
func (d *Device) newImageCache() (_ *imageCache, err error) {
	c := &imageCache{device: d, policy: newImageCachePolicy(), textures: make(map[*imageEntry]*gpuImage), done: make(map[uint64]bool), inflight: make(map[*Frame]struct{})}
	c.policy.maxDimension = d.imageDimension
	defer func() {
		if err != nil {
			c.Close()
		}
	}()
	binding := vulkan.DescriptorSetLayoutBinding{DescriptorType: vulkan.DescriptorTypeCombinedImageSampler, DescriptorCount: 1, StageFlags: vulkan.ShaderStageFragmentBit}
	li := vulkan.DescriptorSetLayoutCreateInfo{SType: vulkan.StructureTypeDescriptorSetLayoutCreateInfo, BindingCount: 1, Bindings: &binding}
	if err = vulkan.Check(d.Dispatch.CreateDescriptorSetLayout(d.Logical, &li, nil, &c.Layout)); err != nil {
		return nil, err
	}
	// Allocate the full cache budget once. No FreeDescriptorSets binding is needed.
	size := vulkan.DescriptorPoolSize{Type: vulkan.DescriptorTypeCombinedImageSampler, DescriptorCount: imageDescriptorSlots}
	pi := vulkan.DescriptorPoolCreateInfo{SType: vulkan.StructureTypeDescriptorPoolCreateInfo, MaxSets: imageDescriptorSlots, PoolSizeCount: 1, PoolSizes: &size}
	if err = vulkan.Check(d.Dispatch.CreateDescriptorPool(d.Logical, &pi, nil, &c.Pool)); err != nil {
		return nil, err
	}
	for i := range c.sets {
		ai := vulkan.DescriptorSetAllocateInfo{SType: vulkan.StructureTypeDescriptorSetAllocateInfo, DescriptorPool: c.Pool, DescriptorSetCount: 1, SetLayouts: &c.Layout}
		if err = vulkan.Check(d.Dispatch.AllocateDescriptorSets(d.Logical, &ai, &c.sets[i])); err != nil {
			return nil, err
		}
	}
	sampler := vulkan.SamplerCreateInfo{SType: vulkan.StructureTypeSamplerCreateInfo, MagFilter: vulkan.FilterLinear, MinFilter: vulkan.FilterLinear, MipmapMode: vulkan.SamplerMipmapModeNearest, AddressModeU: vulkan.SamplerAddressModeClampToEdge, AddressModeV: vulkan.SamplerAddressModeClampToEdge, AddressModeW: vulkan.SamplerAddressModeClampToEdge}
	if err = vulkan.Check(d.Dispatch.CreateSampler(d.Logical, &sampler, nil, &c.Sampler)); err != nil {
		return nil, err
	}
	c.fallback, err = c.create(image.NewNRGBA(image.Rect(0, 0, 1, 1)), 0)
	if err != nil {
		return nil, err
	}
	return c, nil
}

// complete releases resources only after their final sampling fence is signaled.
func (c *imageCache) complete(serial uint64) {
	if serial == 0 {
		return
	}
	c.done[serial] = true
	for c.done[c.policy.completed+1] {
		delete(c.done, c.policy.completed+1)
		c.policy.completed++
	}
	c.dispose(c.policy.collect())
}

// resolve is invoked after a reusable frame slot has been selected. Upload
// bytes live in that slot's staging buffer until its fence signals.
// On error the frame's serial and new entries are released by abort (the
// caller invokes it for every failure before a successful Submit).
func (c *imageCache) resolve(f *Frame, batches []Batch) ([]Batch, error) {
	// Completion is otherwise observed only when a slot is recorded again; a
	// slot the compositor keeps idle would block the contiguous completed
	// serial and pin every later texture. Poll without waiting.
	if err := c.pollInflight((*Frame).Ready); err != nil {
		return nil, err
	}
	c.serial++
	f.imageSerial = c.serial
	f.imageCopies = f.imageCopies[:0]
	c.dispose(c.policy.begin(c.serial, c.policy.completed))
	c.batches = append(c.batches[:0], batches...)
	result := c.batches
	size := 0 // of the staged pixels
	// Validate the entire frame before creating or changing any GPU resources.
	// In particular, do not partially record an over-budget frame.
	seen := make(map[image.Image]bool)
	count, bytes := 0, 0
	for _, batch := range result {
		key := batch.Source
		if key == nil {
			continue
		}
		if !reflect.TypeOf(key).Comparable() {
			return nil, fmt.Errorf("image cache: image identity must be comparable")
		}
		if seen[key] {
			continue
		}
		seen[key] = true
		count++
		w, h, n := textureSize(key)
		if w <= 0 || h <= 0 || w > c.policy.maxDimension || h > c.policy.maxDimension {
			return nil, fmt.Errorf("image cache: invalid dimensions %dx%d (maximum %d)", w, h, c.policy.maxDimension)
		}
		if e := c.policy.entries[key]; e != nil {
			bytes += e.bytes
		} else {
			bytes += n
		}
	}
	if count > maxImageTextures || bytes > maxImageBytes {
		return nil, fmt.Errorf("image cache: frame exceeds 64 textures/64 MiB budget")
	}
	for i := range result {
		if result[i].Source == nil {
			continue
		}
		key := result[i].Source
		e, retired, err := c.policy.reserve(key)
		c.dispose(retired)
		if err != nil {
			return nil, err
		}
		size = (size + 3) &^ 3 // a copy of RGBA starts at a multiple of 4
		t := c.textures[e]
		if t == nil {
			// Track the entry before creating GPU objects so abort can drop it.
			f.imageCopies = append(f.imageCopies, imageCopy{entry: e})
			t, err = c.create(key, e.slot)
			if err != nil {
				return nil, err
			}
			c.textures[e] = t
			b := key.Bounds()
			cp := imageCopy{entry: e, texture: t, offset: vulkan.DeviceSize(size), width: uint32(b.Dx()), height: uint32(b.Dy())}
			if _, ok := key.(*vi.Video); !ok {
				n := image.NewNRGBA(image.Rect(0, 0, b.Dx(), b.Dy()))
				draw.Draw(n, n.Bounds(), key, b.Min, draw.Src)
				cp.pixels = n.Pix
			}
			e.copied = c.serial
			f.imageCopies[len(f.imageCopies)-1] = cp
			size += e.bytes
		} else if v, ok := key.(*vi.Video); ok && e.copied != c.serial && e.version != v.Version() {
			e.copied = c.serial // once, when the frame shows it twice
			f.imageCopies = append(f.imageCopies, imageCopy{entry: e, texture: t, update: true, offset: vulkan.DeviceSize(size), width: uint32(v.Bounds().Dx()), height: uint32(v.Bounds().Dy())})
			size += e.bytes
		}
		result[i].Texture = &t.Texture
	}
	if size > 0 {
		if err := f.stageImages(size); err != nil {
			return nil, err
		}
	}
	return result, nil
}

func (c *imageCache) pollInflight(readyFn func(*Frame) (bool, error)) error {
	for g := range c.inflight {
		ready, err := readyFn(g)
		if err != nil {
			return err
		}
		if ready {
			g.settleImages()
		}
	}
	return nil
}

// abort undoes resolve for a frame that will not be submitted: textures
// created for it were never uploaded, so they are destroyed and their slots
// freed at once (no GPU work references them), and its serial is completed so
// later fences can still release retired textures. The texture of a video that
// it only updated stays, and gets its frame from the next resolve.
func (c *imageCache) abort(f *Frame) {
	for _, cp := range f.imageCopies {
		if cp.update {
			cp.entry.version = 0
			continue
		}
		if t := c.textures[cp.entry]; t != nil {
			c.destroy(t)
			delete(c.textures, cp.entry)
		}
		c.policy.drop(cp.entry)
	}
	f.imageCopies = f.imageCopies[:0]
	c.complete(f.imageSerial)
	f.imageSerial = 0
}

type imageCopy struct {
	entry         *imageEntry
	texture       *gpuImage
	update        bool // the texture was drawn before
	offset        vulkan.DeviceSize
	width, height uint32 // of the picture
	pixels        []byte // RGBA until they are staged; nil for a video
}

// regions are the parts of a copy: the picture, or the three planes of a video,
// Y above U and V side by side, as list.frag reads them.
func (cp *imageCopy) regions() (r [3]vulkan.BufferImageCopy, n uint32) {
	part := func(offset, x, y, w, h uint32) vulkan.BufferImageCopy {
		return vulkan.BufferImageCopy{BufferOffset: cp.offset + vulkan.DeviceSize(offset), ImageSubresource: vulkan.ImageSubresourceLayers{AspectMask: vulkan.ImageAspectColorBit, LayerCount: 1}, ImageOffset: vulkan.Offset3D{X: int32(x), Y: int32(y)}, ImageExtent: vulkan.Extent3D{Width: w, Height: h, Depth: 1}}
	}
	w, h := cp.width, cp.height
	r[0] = part(0, 0, 0, w, h)
	if _, ok := cp.entry.key.(*vi.Video); !ok {
		return r, 1
	}
	r[1] = part(w*h, 0, h, w/2, h/2)
	r[2] = part(w*h+w*h/4, w/2, h, w/2, h/2)
	return r, 3
}

func (c *imageCache) create(source image.Image, slot int) (_ *gpuImage, err error) {
	width, height, _ := textureSize(source)
	format := vulkan.Format(vulkan.FormatR8g8b8a8Unorm)
	if _, ok := source.(*vi.Video); ok {
		format = vulkan.FormatR8Unorm
	}
	return c.texture(width, height, format, vulkan.ImageUsageSampledBit|vulkan.ImageUsageTransferDstBit, c.sets[slot])
}

// texture creates an image in the memory of the GPU, which set samples.
func (c *imageCache) texture(width, height int, format vulkan.Format, usage vulkan.ImageUsageFlags, set vulkan.DescriptorSet) (_ *gpuImage, err error) {
	d := c.device
	t := &gpuImage{Texture: ImageTexture{Set: set}}
	defer func() {
		if err != nil {
			c.destroy(t)
		}
	}()
	ci := vulkan.ImageCreateInfo{SType: vulkan.StructureTypeImageCreateInfo, ImageType: vulkan.ImageType2d, Format: format, Extent: vulkan.Extent3D{Width: uint32(width), Height: uint32(height), Depth: 1}, MipLevels: 1, ArrayLayers: 1, Samples: vulkan.SampleCount1Bit, Tiling: vulkan.ImageTilingOptimal, Usage: usage, SharingMode: vulkan.SharingModeExclusive, InitialLayout: vulkan.ImageLayoutUndefined}
	if err = vulkan.Check(d.Dispatch.CreateImage(d.Logical, &ci, nil, &t.Image)); err != nil {
		return nil, err
	}
	var req vulkan.MemoryRequirements
	d.Dispatch.GetImageMemoryRequirements(d.Logical, t.Image, &req)
	var mem vulkan.PhysicalDeviceMemoryProperties
	d.InstanceDispatch.GetPhysicalDeviceMemoryProperties(d.Physical, &mem)
	index := uint32(math.MaxUint32)
	for i := uint32(0); i < mem.MemoryTypeCount; i++ {
		if req.MemoryTypeBits&(1<<i) != 0 && mem.MemoryTypes[i].PropertyFlags&vulkan.MemoryPropertyDeviceLocalBit != 0 {
			index = i
			break
		}
	}
	if index == math.MaxUint32 {
		return nil, fmt.Errorf("no device-local image memory")
	}
	alloc := vulkan.MemoryAllocateInfo{SType: vulkan.StructureTypeMemoryAllocateInfo, AllocationSize: req.Size, MemoryTypeIndex: index}
	if err = vulkan.Check(d.Dispatch.AllocateMemory(d.Logical, &alloc, nil, &t.Memory)); err != nil {
		return nil, err
	}
	if err = vulkan.Check(d.Dispatch.BindImageMemory(d.Logical, t.Image, t.Memory, 0)); err != nil {
		return nil, err
	}
	view := vulkan.ImageViewCreateInfo{SType: vulkan.StructureTypeImageViewCreateInfo, Image: t.Image, ViewType: vulkan.ImageViewType2d, Format: format, SubresourceRange: vulkan.ImageSubresourceRange{AspectMask: vulkan.ImageAspectColorBit, LevelCount: 1, LayerCount: 1}}
	if err = vulkan.Check(d.Dispatch.CreateImageView(d.Logical, &view, nil, &t.View)); err != nil {
		return nil, err
	}
	info := vulkan.DescriptorImageInfo{Sampler: c.Sampler, ImageView: t.View, ImageLayout: vulkan.ImageLayoutShaderReadOnlyOptimal}
	write := vulkan.WriteDescriptorSet{SType: vulkan.StructureTypeWriteDescriptorSet, DstSet: t.Texture.Set, DescriptorCount: 1, DescriptorType: vulkan.DescriptorTypeCombinedImageSampler, ImageInfo: &info}
	d.Dispatch.UpdateDescriptorSets(d.Logical, 1, &write, 0, nil)
	return t, nil
}

// stageImages writes the pixels of the frame's copies, size bytes in all, to its
// staging buffer.
func (f *Frame) stageImages(size int) error {
	if f.imageStaging == nil || size > f.imageStaging.capacity {
		if f.imageStaging != nil {
			f.imageStaging.Close()
		}
		f.imageStaging = &instanceBuffer{device: f.device}
		b := f.imageStaging
		ci := vulkan.BufferCreateInfo{SType: vulkan.StructureTypeBufferCreateInfo, Size: vulkan.DeviceSize(size), Usage: vulkan.BufferUsageTransferSrcBit, SharingMode: vulkan.SharingModeExclusive}
		if err := vulkan.Check(f.device.Dispatch.CreateBuffer(f.device.Logical, &ci, nil, &b.Buffer)); err != nil {
			return err
		}
		var req vulkan.MemoryRequirements
		f.device.Dispatch.GetBufferMemoryRequirements(f.device.Logical, b.Buffer, &req)
		var mem vulkan.PhysicalDeviceMemoryProperties
		f.device.InstanceDispatch.GetPhysicalDeviceMemoryProperties(f.device.Physical, &mem)
		want := vulkan.MemoryPropertyFlags(vulkan.MemoryPropertyHostVisibleBit | vulkan.MemoryPropertyHostCoherentBit)
		index := uint32(math.MaxUint32)
		for i := uint32(0); i < mem.MemoryTypeCount; i++ {
			if req.MemoryTypeBits&(1<<i) != 0 && mem.MemoryTypes[i].PropertyFlags&want == want {
				index = i
				break
			}
		}
		if index == math.MaxUint32 {
			return fmt.Errorf("no host-coherent image staging memory")
		}
		ai := vulkan.MemoryAllocateInfo{SType: vulkan.StructureTypeMemoryAllocateInfo, AllocationSize: req.Size, MemoryTypeIndex: index}
		if err := vulkan.Check(f.device.Dispatch.AllocateMemory(f.device.Logical, &ai, nil, &b.Memory)); err != nil {
			return err
		}
		if err := vulkan.Check(f.device.Dispatch.BindBufferMemory(f.device.Logical, b.Buffer, b.Memory, 0)); err != nil {
			return err
		}
		b.capacity = size
	}
	var ptr unsafe.Pointer
	if err := vulkan.Check(f.device.Dispatch.MapMemory(f.device.Logical, f.imageStaging.Memory, 0, vulkan.DeviceSize(size), 0, &ptr)); err != nil {
		return err
	}
	mapped := unsafe.Slice((*byte)(ptr), size)
	for i := range f.imageCopies {
		cp := &f.imageCopies[i]
		if v, ok := cp.entry.key.(*vi.Video); ok {
			// Its size is fixed: the frame goes straight to the mapped memory.
			at := mapped[cp.offset:][:0:v.FrameSize()]
			_, cp.entry.version = v.AppendFrame(at)
			continue
		}
		copy(mapped[cp.offset:], cp.pixels)
		cp.pixels = nil
	}
	f.device.Dispatch.UnmapMemory(f.device.Logical, f.imageStaging.Memory)
	return nil
}

// recordFallback transitions a dedicated, never sampled fallback until the
// first list submission. The shader statically requires set 1 on every draw.
func (f *Frame) recordFallback() {
	c := f.device.images
	f.fallbackRecorded = true
	barrier := vulkan.ImageMemoryBarrier2{SType: vulkan.StructureTypeImageMemoryBarrier2, SrcStageMask: vulkan.PipelineStage2None, DstStageMask: vulkan.PipelineStage2FragmentShaderBit, DstAccessMask: vulkan.Access2ShaderSampledReadBit, OldLayout: vulkan.ImageLayoutUndefined, NewLayout: vulkan.ImageLayoutShaderReadOnlyOptimal, SrcQueueFamilyIndex: ^uint32(0), DstQueueFamilyIndex: ^uint32(0), Image: c.fallback.Image, SubresourceRange: vulkan.ImageSubresourceRange{AspectMask: vulkan.ImageAspectColorBit, LevelCount: 1, LayerCount: 1}}
	dep := vulkan.DependencyInfo{SType: vulkan.StructureTypeDependencyInfo, ImageMemoryBarrierCount: 1, ImageMemoryBarriers: &barrier}
	f.device.Dispatch.CmdPipelineBarrier2(f.Commands, &dep)
}

func (f *Frame) recordImages() {
	d := f.device.Dispatch
	for _, copyInfo := range f.imageCopies {
		t := copyInfo.texture
		barrier := vulkan.ImageMemoryBarrier2{SType: vulkan.StructureTypeImageMemoryBarrier2, SrcStageMask: vulkan.PipelineStage2None, DstStageMask: vulkan.PipelineStage2TransferBit, DstAccessMask: vulkan.Access2TransferWriteBit, OldLayout: vulkan.ImageLayoutUndefined, NewLayout: vulkan.ImageLayoutTransferDstOptimal, SrcQueueFamilyIndex: ^uint32(0), DstQueueFamilyIndex: ^uint32(0), Image: t.Image, SubresourceRange: vulkan.ImageSubresourceRange{AspectMask: vulkan.ImageAspectColorBit, LevelCount: 1, LayerCount: 1}}
		if copyInfo.update {
			// Frames sent before may still sample it: the copy waits for them.
			barrier.SrcStageMask = vulkan.PipelineStage2FragmentShaderBit
			barrier.OldLayout = vulkan.ImageLayoutShaderReadOnlyOptimal
		}
		dep := vulkan.DependencyInfo{SType: vulkan.StructureTypeDependencyInfo, ImageMemoryBarrierCount: 1, ImageMemoryBarriers: &barrier}
		d.CmdPipelineBarrier2(f.Commands, &dep)
		regions, n := copyInfo.regions()
		d.CmdCopyBufferToImage(f.Commands, f.imageStaging.Buffer, t.Image, vulkan.ImageLayoutTransferDstOptimal, n, &regions[0])
		barrier.OldLayout = vulkan.ImageLayoutTransferDstOptimal
		barrier.NewLayout = vulkan.ImageLayoutShaderReadOnlyOptimal
		barrier.SrcStageMask = vulkan.PipelineStage2TransferBit
		barrier.SrcAccessMask = vulkan.Access2TransferWriteBit
		barrier.DstStageMask = vulkan.PipelineStage2FragmentShaderBit
		barrier.DstAccessMask = vulkan.Access2ShaderSampledReadBit
		d.CmdPipelineBarrier2(f.Commands, &dep)
	}
}
