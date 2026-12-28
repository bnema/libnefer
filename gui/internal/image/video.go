package image

import (
	"errors"
	"fmt"
	"image"
	"image/color"
	"sync"
)

// Video is a picture whose pixels change: the GPU keeps one texture for it and
// replaces its content. Its frames are planar YUV 4:2:0 (I420, the yuv420p of
// ffmpeg) in BT.709 with limited range, with the chroma on the left. It is black
// before the first one.
//
// SetFrame can be called from any goroutine. It does not request a frame.
type Video struct {
	width, height int

	mu      sync.Mutex
	pix     []byte
	version uint64 // of pix, from 1
}

// MaxTexture is the largest width and height of a texture. That of a video has
// its U and V planes under the Y plane: it is half as high again.
const MaxTexture = 8192

// NewVideo returns a video of a size in pixels, which must be even.
func NewVideo(width, height int) (*Video, error) {
	if width <= 0 || height <= 0 || width > MaxPixels/height || width > MaxTexture || height > MaxTexture*2/3 {
		return nil, ErrSize
	}
	if width%2 != 0 || height%2 != 0 {
		return nil, errors.New("image: the size of a video must be even")
	}
	v := &Video{width: width, height: height, version: 1}
	luma := width * height
	v.pix = make([]byte, luma+luma/2)
	for i := range v.pix {
		v.pix[i] = 128
		if i < luma {
			v.pix[i] = 16
		}
	}
	return v, nil
}

// FrameSize is the number of bytes of a frame.
func (v *Video) FrameSize() int { return v.width * v.height * 3 / 2 }

// SetFrame copies a frame: the Y plane, then U, then V, without padding.
func (v *Video) SetFrame(i420 []byte) error {
	if len(i420) != v.FrameSize() {
		return fmt.Errorf("image: a video frame has %d bytes, not %d", v.FrameSize(), len(i420))
	}
	v.mu.Lock()
	defer v.mu.Unlock()
	copy(v.pix, i420)
	v.version++
	return nil
}

// Version changes with each frame.
func (v *Video) Version() uint64 {
	v.mu.Lock()
	defer v.mu.Unlock()
	return v.version
}

// AppendFrame appends the current frame to b and returns its version.
func (v *Video) AppendFrame(b []byte) ([]byte, uint64) {
	v.mu.Lock()
	defer v.mu.Unlock()
	return append(b, v.pix...), v.version
}

// Bounds is image.Image.Bounds.
func (v *Video) Bounds() image.Rectangle { return image.Rect(0, 0, v.width, v.height) }

// ColorModel is image.Image.ColorModel.
func (v *Video) ColorModel() color.Model { return color.NRGBAModel }

// At is image.Image.At.
func (v *Video) At(x, y int) color.Color {
	if !(image.Point{X: x, Y: y}).In(v.Bounds()) {
		return color.NRGBA{}
	}
	luma := v.width * v.height
	chroma := luma + y/2*(v.width/2) + x/2
	v.mu.Lock()
	l, cb, cr := v.pix[y*v.width+x], v.pix[chroma], v.pix[chroma+luma/4]
	v.mu.Unlock()
	// The shader has the same matrix, but interpolates the chroma.
	c, d, e := 1.164384*(float64(l)-16), float64(cb)-128, float64(cr)-128
	return color.NRGBA{R: clamp(c + 1.792741*e), G: clamp(c - .213249*d - .532909*e), B: clamp(c + 2.112402*d), A: 255}
}

func clamp(v float64) uint8 { return uint8(max(0, min(255, v+.5))) }
