package gui

import "bnema.dev/libnefer/gui/internal/image"

// Video is a picture for Node.Image whose pixels change, such as those of a
// film: one texture is kept for all its frames. SetFrame replaces the frame, from
// any goroutine; then call Renderer.Invalidate on the owner goroutine to show it.
//
// A frame is planar YUV 4:2:0 without padding (I420, the yuv420p of ffmpeg), in
// BT.709 with limited range, with the chroma on the left (chroma_loc left).
// Alias methods are listed by go doc bnema.dev/libnefer/gui/internal/image.Video.
type Video = image.Video

// NewVideo returns a black video. Its width and height are in pixels, and even;
// they are its natural size, as for an image.
func NewVideo(width, height int) (*Video, error) { return image.NewVideo(width, height) }
