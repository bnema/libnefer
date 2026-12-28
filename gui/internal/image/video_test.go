package image

import (
	"bytes"
	"image"
	"image/color"
	"sync"
	"testing"
)

// planes returns a frame with one value in each plane.
func planes(w, h int, y, u, v byte) []byte {
	b := bytes.Repeat([]byte{y}, w*h)
	b = append(b, bytes.Repeat([]byte{u}, w*h/4)...)
	return append(b, bytes.Repeat([]byte{v}, w*h/4)...)
}

func near(got, want color.NRGBA) bool {
	close := func(a, b uint8) bool { return max(a, b)-min(a, b) <= 2 }
	return close(got.R, want.R) && close(got.G, want.G) && close(got.B, want.B) && got.A == want.A
}

func TestVideoColors(t *testing.T) {
	v, err := NewVideo(4, 2)
	if err != nil {
		t.Fatal(err)
	}
	if got := v.At(3, 1).(color.NRGBA); got != (color.NRGBA{A: 255}) {
		t.Errorf("before the first frame: %v", got)
	}
	for _, c := range []struct {
		y, u, v byte
		want    color.NRGBA
	}{
		{235, 128, 128, color.NRGBA{255, 255, 255, 255}},
		{63, 102, 240, color.NRGBA{255, 0, 0, 255}},
		{173, 42, 26, color.NRGBA{0, 255, 0, 255}},
		{32, 240, 118, color.NRGBA{0, 0, 255, 255}},
	} {
		if err := v.SetFrame(planes(4, 2, c.y, c.u, c.v)); err != nil {
			t.Fatal(err)
		}
		if got := v.At(3, 1).(color.NRGBA); !near(got, c.want) {
			t.Errorf("YUV %d %d %d = %v, want %v", c.y, c.u, c.v, got, c.want)
		}
	}
	if got := v.At(4, 0); got != (color.NRGBA{}) {
		t.Errorf("outside: %v", got)
	}
}

// Each pixel takes its own luma, and the chroma of its block of 2 by 2.
func TestVideoPlanes(t *testing.T) {
	v, err := NewVideo(4, 2)
	if err != nil {
		t.Fatal(err)
	}
	frame := planes(4, 2, 63, 102, 240) // red
	frame[0] = 16
	frame[9], frame[11] = 240, 118 // the second block
	for x := range 2 {
		frame[2+x], frame[6+x] = 32, 32
	}
	if err := v.SetFrame(frame); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		at   image.Point
		want color.NRGBA
	}{{image.Pt(1, 0), color.NRGBA{255, 0, 0, 255}}, {image.Pt(1, 1), color.NRGBA{255, 0, 0, 255}}, {image.Pt(2, 0), color.NRGBA{0, 0, 255, 255}}, {image.Pt(3, 1), color.NRGBA{0, 0, 255, 255}}} {
		if got := v.At(c.at.X, c.at.Y).(color.NRGBA); !near(got, c.want) {
			t.Errorf("%v = %v, want %v", c.at, got, c.want)
		}
	}
	if v.At(0, 0) == v.At(1, 0) {
		t.Error("two lumas give one color")
	}
}

func TestVideoRefusals(t *testing.T) {
	for _, size := range [][2]int{{0, 2}, {2, -2}, {3, 2}, {2, 3}, {1 << 40, 1 << 40}, {8192, 4096}, {8194, 2}, {2, 5462}} {
		if _, err := NewVideo(size[0], size[1]); err == nil {
			t.Errorf("%v accepted", size)
		}
	}
	v, err := NewVideo(4, 2)
	if err != nil {
		t.Fatal(err)
	}
	for _, n := range []int{0, 11, 13} {
		if v.SetFrame(make([]byte, n)) == nil {
			t.Errorf("a frame of %d bytes accepted", n)
		}
	}
	if v.Version() != 1 {
		t.Error("a refused frame changed the video")
	}
}

// A frame is read whole while others are set, and stays when its source changes.
func TestVideoConcurrentFrames(t *testing.T) {
	v, err := NewVideo(64, 64)
	if err != nil {
		t.Fatal(err)
	}
	var setting sync.WaitGroup
	setting.Go(func() {
		frame := make([]byte, v.FrameSize())
		for i := range 500 {
			for j := range frame {
				frame[j] = byte(i)
			}
			if err := v.SetFrame(frame); err != nil {
				t.Error(err)
			}
		}
	})
	var got []byte
	var last uint64
	for range 500 {
		var version uint64
		got, version = v.AppendFrame(got[:0])
		if version < last {
			t.Fatalf("version %d after %d", version, last)
		}
		if last = version; version > 1 && bytes.Count(got, got[:1]) != len(got) {
			t.Fatal("two frames in one")
		}
	}
	setting.Wait()
	if v.Version() != 501 {
		t.Errorf("version %d", v.Version())
	}
}
