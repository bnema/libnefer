package gui

import (
	"bnema.dev/libnefer/gui/internal/presentation/shaders"
	"bnema.dev/libnefer/gui/internal/presentation/vkdevice"
	"bnema.dev/libnefer/gui/internal/text"
	"bnema.dev/libnefer/gui/internal/ui"
)

// DrawList and AtlasUpload are Output.List, the frame of a draw-list Renderer.
type (
	DrawList    = ui.DrawList
	AtlasUpload = ui.AtlasUpload
)

// What a program needs to draw a DrawList with its own Vulkan device; see
// [DrawShaders].
const (
	// DrawVec4s is the number of vec4 instance attributes, at locations from 0.
	DrawVec4s = 13
	// AtlasSize is the width and height of the R8 glyph atlas, in texels.
	AtlasSize = vkdevice.AtlasSize
	// AtlasLayers is the number of layers of the atlas.
	AtlasLayers = vkdevice.AtlasPages
)

// DrawShaders returns the SPIR-V of the shaders of a DrawList, to draw six
// vertices for each instance as a triangle list.
//
// The vertex shader takes a vec2, the size of the target in pixels, as its push
// constant. The fragment shader samples the atlas, a 2D array at set 0 binding
// 0 with linear filtering, and writes a linear, premultiplied colour, for an
// sRGB target blended with one and one minus source alpha.
func DrawShaders() (vertex, fragment []byte) {
	return shaders.ListVertex, shaders.OverlayFragment
}

// NewDrawRenderer returns a Renderer which opens no GPU and draws nothing: each
// frame is Output.List, for a program which draws with its own device, such as
// a game. It runs where the package builds, Windows included.
//
// fonts holds font files by name; when it is empty the fonts of the system are
// used, as by NewRenderer. cfg.MainDevice, cfg.Formats and cfg.Transparent are
// ignored. Node.Image is not supported: Render then fails.
func NewDrawRenderer(cfg RendererConfig, fonts map[string][]byte) (*Renderer, error) {
	if len(fonts) == 0 {
		return ui.NewDrawRenderer(cfg, text.SystemSource{})
	}
	return ui.NewDrawRenderer(cfg, text.MemorySource(fonts))
}
