package ui

import (
	"fmt"

	"bnema.dev/libnefer/gui/internal/presentation/session"
	"bnema.dev/libnefer/gui/internal/presentation/vkdevice"
	"bnema.dev/libnefer/gui/internal/text"
)

// NewRenderer opens the GPU for cfg.MainDevice and loads fonts and styles. It
// allocates no images.
func NewRenderer(cfg RendererConfig) (*Renderer, error) {
	formats := make([]vkdevice.Format, len(cfg.Formats))
	for i, f := range cfg.Formats {
		formats[i] = vkdevice.Format{FourCC: f.FourCC, Modifier: f.Modifier}
	}
	t, err := session.NewTarget(session.TargetConfig{MainDevice: cfg.MainDevice, Formats: formats, Transparent: cfg.Transparent})
	if err != nil {
		return nil, fmt.Errorf("gui: open renderer: %w", err)
	}
	r, err := newRenderer(cfg, t, text.SystemSource{})
	if err != nil {
		_ = t.Close()
		return nil, err
	}
	return r, nil
}
