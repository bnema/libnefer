//go:build linux

package vkdevice

import (
	"image"
	"image/color"
	"testing"

	vi "bnema.dev/libnefer/gui/internal/image"
)

func newVideo(t *testing.T, w, h int) *vi.Video {
	t.Helper()
	v, err := vi.NewVideo(w, h)
	if err != nil {
		t.Fatal(err)
	}
	return v
}

// setFrame gives a video the same planes everywhere, but for its last block of
// 2 by 2 pixels, which is blue.
func setFrame(t *testing.T, v *vi.Video, y, cb, cr byte) {
	t.Helper()
	w, h := v.Bounds().Dx(), v.Bounds().Dy()
	frame := make([]byte, v.FrameSize())
	for i := range frame {
		switch {
		case i < w*h:
			frame[i] = y
		case i < w*h*5/4:
			frame[i] = cb
		default:
			frame[i] = cr
		}
	}
	for _, i := range []int{w*h - 1, w*h - 2, w*h - w - 1, w*h - w - 2} {
		frame[i] = 32
	}
	frame[w*h*5/4-1], frame[w*h*3/2-1] = 240, 118
	if err := v.SetFrame(frame); err != nil {
		t.Fatal(err)
	}
}

func showVideo(v *vi.Video, x, y, w, h float32) ([]Instance, []Batch) {
	q := quad(x, y, w, h, 1, 1, 1, 1)
	q.KindLayer[0] = 7
	q.UV = [4]float32{0, 0, 1, 1}
	return []Instance{q}, []Batch{{Count: 1, Source: v}}
}

// Every frame shows in one texture, with the colors that At gives, up to the
// edges of the planes.
func TestGPUVideoFrames(t *testing.T) {
	d := openGPU(t)
	c := newCanvas(t, d, 16, 8, exportableModifiers(t, d)[0])
	v := newVideo(t, 16, 8)
	instances, batches := showVideo(v, 0, 0, 16, 8)
	expect(t, c.draw(t, instances, nil, batches), 8, 4, color.NRGBA{A: 255}, 1)
	texture := d.images.textures[d.images.policy.entries[v]]
	if texture == nil {
		t.Fatal("no texture")
	}
	staging := c.frame.imageStaging
	for _, f := range [][3]byte{{63, 102, 240}, {173, 42, 26}, {235, 128, 128}, {63, 102, 240}} {
		setFrame(t, v, f[0], f[1], f[2])
		img := c.draw(t, instances, nil, batches)
		// Away from the blue block, whose chroma is blended with its neighbors.
		for _, at := range []image.Point{{X: 0, Y: 0}, {X: 15, Y: 0}, {X: 0, Y: 7}, {X: 8, Y: 4}} {
			expect(t, img, at.X, at.Y, v.At(at.X, at.Y).(color.NRGBA), 2)
		}
		expect(t, img, 15, 7, blue, 2)
	}
	if d.images.textures[d.images.policy.entries[v]] != texture || len(d.images.textures) != 1 || c.frame.imageStaging != staging {
		t.Error("a frame made new GPU objects")
	}
	// Without a new frame, nothing is copied.
	c.draw(t, instances, nil, batches)
	if n := c.frame.imageStaging; n != staging || d.images.policy.entries[v].copied == d.images.serial {
		t.Error("the same frame was copied again")
	}
}

// Frames that are in flight together share the texture.
func TestGPUVideoFramesInFlight(t *testing.T) {
	d := openGPU(t)
	modifier := exportableModifiers(t, d)[0]
	v := newVideo(t, 1280, 720)
	var canvases []*canvas
	for range 3 {
		canvases = append(canvases, newCanvas(t, d, 64, 36, modifier))
	}
	instances, batches := showVideo(v, 0, 0, 64, 36)
	want := [][3]byte{{63, 102, 240}, {173, 42, 26}, {235, 128, 128}}
	colors := []color.NRGBA{red, green, white}
	for round := range 5 {
		for i, c := range canvases {
			setFrame(t, v, want[i][0], want[i][1], want[i][2])
			if err := c.frame.RecordList(c.img, c.pipe, c.w, c.h, instances, nil, batches, round == 0, true); err != nil {
				t.Fatal(err)
			}
			if err := c.frame.Submit(nil); err != nil {
				t.Fatal(err)
			}
		}
		for i, c := range canvases {
			waitFrame(t, c.frame)
			expect(t, c.pixels(t), 20, 10, colors[i], 2)
		}
	}
}

// A video that a frame shows twice is copied once, beside an image.
func TestGPUVideoTwiceWithImage(t *testing.T) {
	d := openGPU(t)
	c := newCanvas(t, d, 24, 8, exportableModifiers(t, d)[0])
	v := newVideo(t, 8, 8)
	setFrame(t, v, 63, 102, 240)
	instances, batches := pictures([]image.Image{solid(3, 1, green)})
	instances[0].Bounds = [4]float32{0, 0, 8, 8}
	for _, x := range []float32{8, 16} {
		more, _ := showVideo(v, x, 0, 8, 8)
		batches = append(batches, Batch{First: uint32(len(instances)), Count: 1, Source: v})
		instances = append(instances, more...)
	}
	img := c.draw(t, instances, nil, batches)
	expect(t, img, 4, 4, green, 0)
	expect(t, img, 9, 1, red, 2)
	expect(t, img, 17, 1, red, 2)
	setFrame(t, v, 235, 128, 128)
	img = c.draw(t, instances, nil, batches)
	if n := len(c.frame.imageCopies); n != 1 {
		t.Errorf("%d copies of one frame", n)
	}
	expect(t, img, 4, 4, green, 0)
	expect(t, img, 9, 1, white, 2)
	expect(t, img, 17, 1, white, 2)
}

// The bytes of a video are not always a multiple of 4, which the copy of an image
// after it needs.
func TestGPUImageAfterVideo(t *testing.T) {
	d := openGPU(t)
	c := newCanvas(t, d, 16, 8, exportableModifiers(t, d)[0])
	v := newVideo(t, 6, 6)
	setFrame(t, v, 63, 102, 240)
	instances, batches := showVideo(v, 0, 0, 6, 6)
	more, _ := pictures([]image.Image{solid(3, 1, green)})
	more[0].Bounds = [4]float32{8, 0, 8, 8}
	img := c.draw(t, append(instances, more...), nil, append(batches, Batch{First: 1, Count: 1, Source: solid(3, 1, green)}))
	expect(t, img, 1, 1, red, 2)
	expect(t, img, 12, 4, green, 0)
}

// A video has the opacity and the rounded corners of its element.
func TestGPUVideoOpacityAndCorners(t *testing.T) {
	d := openGPU(t)
	c := newCanvas(t, d, 16, 16, exportableModifiers(t, d)[0])
	v := newVideo(t, 16, 16)
	setFrame(t, v, 63, 102, 240)
	instances, batches := showVideo(v, 0, 0, 16, 16)
	instances[0].Color[3] = .5
	instances[0].Radii = [4]float32{8, 0, 0, 0}
	img := c.draw(t, instances, nil, batches)
	expect(t, img, 0, 0, clear0, 0)
	expect(t, img, 8, 8, color.NRGBA{128, 0, 0, 128}, 2)
	expect(t, img, 15, 0, color.NRGBA{128, 0, 0, 128}, 2)
}

// The texture of a video that is no longer shown makes room for others, and
// comes back with its last frame.
func TestGPUVideoEviction(t *testing.T) {
	d := openGPU(t)
	c := newCanvas(t, d, 8, 9, exportableModifiers(t, d)[0])
	v := newVideo(t, 8, 8)
	setFrame(t, v, 63, 102, 240)
	instances, batches := showVideo(v, 0, 0, 8, 8)
	c.draw(t, instances, nil, batches)
	others := make([]image.Image, maxImageTextures)
	for i := range others {
		others[i] = solid(1, 1, blue)
	}
	many, manyBatches := pictures(others)
	expect(t, c.draw(t, many, nil, manyBatches), 7, 7, blue, 0)
	if d.images.policy.entries[v] != nil {
		t.Fatal("the video kept its texture")
	}
	setFrame(t, v, 173, 42, 26)
	expect(t, c.draw(t, instances, nil, batches), 1, 1, green, 2)
}

// A refused frame keeps the texture of a video, and its picture comes with the
// next one.
func TestGPUVideoAfterRefusedFrame(t *testing.T) {
	d := openGPU(t)
	c := newCanvas(t, d, 8, 8, exportableModifiers(t, d)[0])
	v := newVideo(t, 8, 8)
	setFrame(t, v, 63, 102, 240)
	instances, batches := showVideo(v, 0, 0, 8, 8)
	refuse := func(initial bool) {
		t.Helper()
		bad := []Batch{batches[0], {First: 9, Count: 1}}
		if err := c.frame.RecordList(c.img, c.pipe, c.w, c.h, instances, nil, bad, initial, true); err == nil {
			t.Fatal("recorded a batch out of range")
		}
	}
	refuse(true)
	if len(d.images.textures) != 0 {
		t.Fatal("a texture without content stayed")
	}
	expect(t, c.draw(t, instances, nil, batches), 1, 1, red, 2)
	texture := d.images.textures[d.images.policy.entries[v]]
	setFrame(t, v, 173, 42, 26)
	refuse(false)
	if texture == nil || d.images.textures[d.images.policy.entries[v]] != texture {
		t.Fatal("the texture did not stay")
	}
	expect(t, c.draw(t, instances, nil, batches), 1, 1, green, 2)
}
