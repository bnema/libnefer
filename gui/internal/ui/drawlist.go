package ui

import (
	"errors"
	"unsafe"

	"bnema.dev/libnefer/gui/internal/layout"
	"bnema.dev/libnefer/gui/internal/presentation/session"
	"bnema.dev/libnefer/gui/internal/presentation/vkdevice"
	"bnema.dev/libnefer/gui/internal/render"
	"bnema.dev/libnefer/gui/internal/text"
)

// NewDrawRenderer returns a Renderer which opens no GPU: each frame is a
// DrawList. It reads fonts from fonts and ignores cfg.MainDevice, cfg.Formats
// and cfg.Transparent.
func NewDrawRenderer(cfg RendererConfig, fonts text.FontSource) (*Renderer, error) {
	p, err := render.NewPreparer(vkdevice.AtlasSize, vkdevice.AtlasPages)
	if err != nil {
		return nil, err
	}
	return newRenderer(cfg, &listTarget{preparer: p}, fonts)
}

// listTarget prepares the quads of a frame and leaves their drawing to the
// application.
type listTarget struct {
	preparer *render.Preparer
	quads    []render.Quad
	list     render.ListBuffer
	uploads  []session.AtlasUpload
	w, h     int32
}

func (t *listTarget) Resize(width, height int32) { t.w, t.h = width, height }

func (t *listTarget) Draw(display []layout.Command, scale float64, out *session.Output) (bool, error) {
	frame, err := t.preparer.PrepareInto(t.quads, display, scale, int(t.w), int(t.h))
	if err != nil {
		return false, err
	}
	t.quads = frame.Quads
	instances, batches, stats := t.list.List(frame)
	defer t.list.Release() // of the images of a refused frame
	if len(stats.Skipped) != 0 {
		return false, errors.New("gui: draw list: unsupported drawing operation")
	}
	for _, b := range batches {
		if b.Source != nil {
			clear(t.quads)
			return false, errors.New("gui: draw list: images are not supported")
		}
	}
	instances = render.Flatten(instances, batches)
	clear(t.uploads) // the pixels of the last frame
	t.uploads = t.uploads[:0]
	for _, u := range frame.Uploads {
		t.uploads = append(t.uploads, session.AtlasUpload{
			Layer: u.Page, X: u.Rect.Min.X, Y: u.Rect.Min.Y, Width: u.Rect.Dx(), Height: u.Rect.Dy(), Pixels: u.Bytes,
		})
	}
	// The application takes the uploads with the frame.
	t.preparer.Submitted(frame.Uploads)
	*out = session.Output{
		Width: t.w, Height: t.h, ReleaseFD: -1, // no buffer to present
		Acquire: session.Timeline{FD: -1}, Release: session.Timeline{FD: -1},
		List: session.DrawList{Count: len(instances), Uploads: t.uploads},
	}
	if len(instances) > 0 {
		out.List.Instances = unsafe.Slice((*byte)(unsafe.Pointer(&instances[0])), len(instances)*int(unsafe.Sizeof(instances[0])))
	}
	return true, nil
}

func (*listTarget) Released(uint64) error              { return nil }
func (*listTarget) Waiting() bool                      { return false }
func (t *listTarget) SetTextLook(look layout.TextLook) { t.preparer.SetText(look) }
func (t *listTarget) DropGlyphs()                      { t.preparer.Atlas.Clear() }
func (*listTarget) Close() error                       { return nil }
