package gui

import "bnema.dev/libnefer/gui/internal/ui"

// NewRenderer opens the GPU named by cfg.MainDevice and loads fonts and
// styles. It allocates no images.
func NewRenderer(cfg RendererConfig) (*Renderer, error) { return ui.NewRenderer(cfg) }
