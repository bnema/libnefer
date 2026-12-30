//go:build linux

package vkdevice

import (
	"fmt"

	"bnema.dev/purego-vulkan/vulkan"
)

// groupImages are the pictures that groups are drawn in, of the size of the
// window, whose pipeline has them. The frames share them: they are drawn one
// after the other, and barriers keep the order.
type groupImages struct {
	nested []groupImage // by depth
	blur   groupImage   // for a blur in one direction
}

type groupImage struct {
	*gpuImage
	pool vulkan.DescriptorPool
	idle int // frames since the last one that needed it
}

// groupIdle is how many frames that do not need a picture free it.
const groupIdle = 120

func (p *Pipeline) newGroupImage(width, height int32) (g groupImage, err error) {
	d, c := p.device, p.device.images
	defer func() {
		if err != nil {
			p.closeGroupImage(&g)
		}
	}()
	size := vulkan.DescriptorPoolSize{Type: vulkan.DescriptorTypeCombinedImageSampler, DescriptorCount: 1}
	pool := vulkan.DescriptorPoolCreateInfo{SType: vulkan.StructureTypeDescriptorPoolCreateInfo, MaxSets: 1, PoolSizeCount: 1, PoolSizes: &size}
	if err = vulkan.Check(d.Dispatch.CreateDescriptorPool(d.Logical, &pool, nil, &g.pool)); err != nil {
		return g, err
	}
	var set vulkan.DescriptorSet
	alloc := vulkan.DescriptorSetAllocateInfo{SType: vulkan.StructureTypeDescriptorSetAllocateInfo, DescriptorPool: g.pool, DescriptorSetCount: 1, SetLayouts: &c.Layout}
	if err = vulkan.Check(d.Dispatch.AllocateDescriptorSets(d.Logical, &alloc, &set)); err != nil {
		return g, err
	}
	g.gpuImage, err = c.texture(int(width), int(height), vulkan.FormatB8g8r8a8Unorm, vulkan.ImageUsageSampledBit|vulkan.ImageUsageColorAttachmentBit, set)
	return g, err
}

func (p *Pipeline) closeGroupImage(g *groupImage) {
	if g.gpuImage != nil {
		p.device.images.destroy(g.gpuImage)
	}
	if g.pool != 0 {
		p.device.Dispatch.DestroyDescriptorPool(p.device.Logical, g.pool, nil)
	}
	*g = groupImage{}
}

func (p *Pipeline) closeGroups() {
	for i := range p.groups.nested {
		p.closeGroupImage(&p.groups.nested[i])
	}
	p.closeGroupImage(&p.groups.blur)
	p.groups = groupImages{}
}

// needGroups makes the pictures for the groups of a frame, and frees those that were
// not needed for a while, once the GPU is done with all frames.
func (p *Pipeline) needGroups(width, height int32, batches []Batch) error {
	depth, most, blurs := 0, 0, false
	for i := range batches {
		switch batches[i].Pass {
		case PassBegin:
			depth++
			most = max(most, depth)
		case PassBlur:
			blurs = true
		case PassEnd:
			depth--
		}
		if depth < 0 || batches[i].Pass == PassBlur && (depth == 0 || i+1 == len(batches) || batches[i+1].Pass != PassEnd) {
			return fmt.Errorf("unbalanced groups")
		}
	}
	if depth != 0 {
		return fmt.Errorf("unbalanced groups")
	}
	g := &p.groups
	done := len(p.device.images.inflight) == 0 // resolve has just settled those that ended
	// The deeper ones are idle for longer: they are freed from the end.
	for i := len(g.nested) - 1; i >= most; i-- {
		if g.nested[i].idle++; g.nested[i].idle > groupIdle && done {
			p.closeGroupImage(&g.nested[i])
			g.nested = g.nested[:i]
		}
	}
	for i := range min(most, len(g.nested)) {
		g.nested[i].idle = 0
	}
	if g.blur.idle++; blurs {
		g.blur.idle = 0
	} else if g.blur.gpuImage != nil && g.blur.idle > groupIdle && done {
		p.closeGroupImage(&g.blur)
	}
	for len(g.nested) < most {
		one, err := p.newGroupImage(width, height)
		if err != nil {
			return fmt.Errorf("picture of a group: %w", err)
		}
		g.nested = append(g.nested, one)
	}
	if blurs && g.blur.gpuImage == nil {
		var err error
		if g.blur, err = p.newGroupImage(width, height); err != nil {
			return fmt.Errorf("picture of a blur: %w", err)
		}
	}
	return nil
}

// Groups returns the pictures that are kept. Tests only.
func (p *Pipeline) Groups() []vulkan.Image {
	var all []vulkan.Image
	for _, g := range append(p.groups.nested[:len(p.groups.nested):len(p.groups.nested)], p.groups.blur) {
		if g.gpuImage != nil {
			all = append(all, g.Image)
		}
	}
	return all
}

// painter records the batches of a frame, from picture to picture.
type painter struct {
	f     *Frame
	pipe  *Pipeline
	img   vulkan.Image // of the window
	area  vulkan.Rect2D
	open  []vulkan.Rect2D // areas of the open groups
	ready *groupImage     // blurred, for the next PassEnd
}

// begin starts to draw in a picture. fresh clears it first.
func (w *painter) begin(view vulkan.ImageView, area vulkan.Rect2D, fresh bool) {
	sc := &w.f.scratch
	load := vulkan.AttachmentLoadOp(vulkan.AttachmentLoadOpLoad)
	if fresh {
		load = vulkan.AttachmentLoadOpClear
	}
	sc.attachment = vulkan.RenderingAttachmentInfo{SType: vulkan.StructureTypeRenderingAttachmentInfo, ImageView: view, ImageLayout: vulkan.ImageLayoutColorAttachmentOptimal, LoadOp: load, StoreOp: vulkan.AttachmentStoreOpStore}
	sc.rendering = vulkan.RenderingInfo{SType: vulkan.StructureTypeRenderingInfo, RenderArea: area, LayerCount: 1, ColorAttachmentCount: 1, ColorAttachments: &sc.attachment}
	w.f.device.Dispatch.CmdBeginRendering(w.f.Commands, &sc.rendering)
}

func (w *painter) end() { w.f.device.Dispatch.CmdEndRendering(w.f.Commands) }

// move is a change of what a picture of a group is used for.
type move uint8

const (
	toDraw   move = iota // forget it, to draw in it
	toRead               // drawn, to be sampled
	toResume             // drawn, to go on
)

func (w *painter) barrier(img vulkan.Image, m move) {
	b, dep := &w.f.scratch.barrier, &w.f.scratch.dependency
	*b = vulkan.ImageMemoryBarrier2{
		SType:        vulkan.StructureTypeImageMemoryBarrier2,
		SrcStageMask: vulkan.PipelineStage2ColorAttachmentOutputBit, SrcAccessMask: vulkan.Access2ColorAttachmentWriteBit,
		DstStageMask: vulkan.PipelineStage2ColorAttachmentOutputBit, DstAccessMask: vulkan.Access2ColorAttachmentWriteBit | vulkan.Access2ColorAttachmentReadBit,
		OldLayout: vulkan.ImageLayoutColorAttachmentOptimal, NewLayout: vulkan.ImageLayoutColorAttachmentOptimal,
		SrcQueueFamilyIndex: ^uint32(0), DstQueueFamilyIndex: ^uint32(0), Image: img,
		SubresourceRange: vulkan.ImageSubresourceRange{AspectMask: vulkan.ImageAspectColorBit, LevelCount: 1, LayerCount: 1},
	}
	switch m {
	case toDraw:
		// The last use, in this frame or in one before, was to sample it.
		b.SrcStageMask, b.SrcAccessMask, b.OldLayout = vulkan.PipelineStage2FragmentShaderBit, 0, vulkan.ImageLayoutUndefined
	case toRead:
		b.DstStageMask, b.DstAccessMask, b.NewLayout = vulkan.PipelineStage2FragmentShaderBit, vulkan.Access2ShaderSampledReadBit, vulkan.ImageLayoutShaderReadOnlyOptimal
	}
	*dep = vulkan.DependencyInfo{SType: vulkan.StructureTypeDependencyInfo, ImageMemoryBarrierCount: 1, ImageMemoryBarriers: b}
	w.f.device.Dispatch.CmdPipelineBarrier2(w.f.Commands, dep)
}

func (w *painter) draw(b *Batch, set *vulkan.DescriptorSet) {
	d := w.f.device.Dispatch
	if set != nil {
		d.CmdBindDescriptorSets(w.f.Commands, vulkan.PipelineBindPointGraphics, w.pipe.Layout, 1, 1, set, 0, nil)
	}
	d.CmdDraw(w.f.Commands, 6, b.Count, 0, b.First)
}

// paint records one batch.
func (w *painter) paint(b *Batch) {
	groups := &w.pipe.groups
	switch b.Pass {
	case PassDraw:
		if b.Source != nil {
			w.draw(b, &b.Texture.Set)
		} else {
			w.draw(b, nil)
		}
	case PassBegin:
		w.end()
		area := rect2D(b.Area)
		g := &groups.nested[len(w.open)]
		w.open = append(w.open, area)
		w.barrier(g.Image, toDraw)
		w.begin(g.View, area, true)
	case PassBlur:
		w.end()
		g := &groups.nested[len(w.open)-1]
		w.barrier(g.Image, toRead)
		w.barrier(groups.blur.Image, toDraw)
		w.begin(groups.blur.View, rect2D(b.Area), true)
		w.draw(b, &g.Texture.Set)
		w.unbind()
		w.ready = &groups.blur
	case PassEnd:
		w.end()
		g := &groups.nested[len(w.open)-1]
		if w.ready != nil {
			g, w.ready = w.ready, nil
		}
		w.barrier(g.Image, toRead)
		w.open = w.open[:len(w.open)-1]
		if n := len(w.open); n > 0 {
			w.barrier(groups.nested[n-1].Image, toResume)
			w.begin(groups.nested[n-1].View, w.open[n-1], false)
		} else {
			w.barrier(w.img, toResume)
			w.begin(w.f.View, w.area, false)
		}
		w.draw(b, &g.Texture.Set)
		w.unbind()
	}
}

// unbind keeps a picture that is drawn in later from being bound for sampling:
// the shader names set 1 in every draw.
func (w *painter) unbind() {
	w.f.device.Dispatch.CmdBindDescriptorSets(w.f.Commands, vulkan.PipelineBindPointGraphics, w.pipe.Layout, 1, 1, &w.f.device.images.fallback.Texture.Set, 0, nil)
}

func rect2D(a [4]int32) vulkan.Rect2D {
	return vulkan.Rect2D{Offset: vulkan.Offset2D{X: a[0], Y: a[1]}, Extent: vulkan.Extent2D{Width: uint32(a[2]), Height: uint32(a[3])}}
}
