package vkdevice

import (
	"image"

	"bnema.dev/purego-vulkan/vulkan"
)

// AtlasSize and AtlasPages are shared with the CPU preparer at the session boundary.
const AtlasSize = 1024
const AtlasPages = 4

// Instance is a physical-pixel list quad. Color is straight sRGB; the shader
// premultiplies it. Clip uses x/y/width/height, radii are TL/TR/BR/BL.
// KindLayer.x = 6 samples set 1 binding 0 as a 2D image texture, and 7 as the
// planes of a video.
type Instance struct {
	Bounds [4]float32
	Color  [4]float32
	Clip   [4]float32
	Radii  [4]float32
	// UV stores normalized atlas min/max. KindLayer.x is 1 for glyphs;
	// KindLayer.y selects the array layer. Rectangles keep both zero.
	UV        [4]float32
	KindLayer [4]float32
	Widths    [4]float32 // top, right, bottom, left
	// Sides are the top, right, bottom and left straight RGBA. For glyphs,
	// Sides[0] holds the linear luminance of the text and of what is under it,
	// then the weight of linear blending, 0 for none.
	Sides  [4][4]float32
	Shape  [4]float32 // original box for outline/shadow
	Shadow [4]float32 // offset x/y, blur, spread
}

// Batch preserves the painter's order. Non-image runs use set 0 (atlas);
// image draws bind Texture at set 1. Source is borrowed until cache resolution.
// The image's interface value must be comparable and its pixels immutable,
// except those of a *image.Video of this module.
// First indexes the shared instance buffer; Count is the instance count.
type Batch struct {
	First, Count uint32
	Source       image.Image
	Texture      *ImageTexture
}

// ImageTexture owns a GPU image and the descriptor slot assigned by the cache.
// Its lifetime is gated by the last frame fence that sampled it.
type ImageTexture struct {
	Set vulkan.DescriptorSet
}
