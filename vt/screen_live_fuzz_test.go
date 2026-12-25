package vt

import (
	"testing"

	renderer "bnema.dev/libnefer/vt/core"
)

const liveSeed = "one two three\r\n界👍\x1b[31;48;2;1;2;3mx\x1b7\x1b[2;3r\x1b[?6h\x1b[?1049h\x1b[>5u\x1b(0qq\x1b[3b\x1b]0;t\x07\x1b]9;4;1\x07\x1b[6n\x1b[?1049l\x1b8\xe7\x95\x8c\x1b[?2004h\x1b[3J\x1b[c"

func FuzzRestoreLive(f *testing.F) {
	for _, s := range []*Screen{NewScreen(8, 3), NewScreen(0, 0)} {
		for _, output := range []string{"", liveSeed, "ab\x1b[?1049hcd\x1b[1", "\x1b]0;x"} {
			s.Write([]byte(output))
			data, err := s.MarshalLive()
			if err != nil {
				f.Fatal(err)
			}
			f.Add(data)
			f.Add(data[liveHeaderBytes:])
		}
	}
	config := HistoryConfig{MaxRows: 4, ChunkRows: 2}
	f.Fuzz(func(t *testing.T, data []byte) {
		// The bytes are tried as they are, and as a body with a valid header.
		for _, input := range [][]byte{data, liveFrame(data)} {
			s, err := RestoreLive(input, config)
			if err != nil {
				continue
			}
			// Large grids only slow the fuzzer down.
			if s.Columns()*s.Rows() > 4096 || s.Columns() > 512 || s.Rows() > 512 {
				continue
			}
			if _, err := s.MarshalLive(); err != nil {
				t.Fatalf("a restored screen cannot be saved: %v", err)
			}
			s.Write([]byte("x\x1b[6n界\x1b[3b\x1b[2@\x1b[2P\x1b[L\x1bM\x1b[K\x1b8y\r\n\n\n\x1b[?1049lz\r\n\n\n\x1b[?1049hw\x1b[J\x1b[3J"))
			s.Resize(5, 2)
			s.Write([]byte("\x1b8abcdefghijkl\r\n\n"))
			s.Resize(11, 6)
			s.Write([]byte("\x1b[?1049l\x1b8界界界界界界\r\n\n\n\n\n\n"))
			s.Snapshot()
		}
	})
}

func FuzzRestoreLiveContinues(f *testing.F) {
	for _, cut := range []uint16{0, 7, 16, 40, 90} {
		f.Add([]byte(liveSeed), cut, uint8(8), uint8(3), uint8(5), uint8(2))
	}
	f.Fuzz(func(t *testing.T, data []byte, cut uint16, width, height, newWidth, newHeight uint8) {
		if len(data) > 2048 {
			return
		}
		at := int(cut) % (len(data) + 1)
		// The resize falls in the middle of what follows the cut.
		middle := at + (len(data)-at)/2
		steps := []liveStep{
			{host: func(s *Screen) { s.SetDefaultColors(renderer.RGB{R: 1}, renderer.RGB{B: 2}, true) }},
			liveOut(string(data[:middle])),
			liveResize(int(newWidth%32), int(newHeight%12)),
			liveOut(string(data[middle:])),
		}
		newScreen := liveScreen(int(width%32), int(height%12), HistoryConfig{MaxRows: 16, ChunkRows: 4})
		if imagesAt(newScreen, data[:at]) {
			return
		}
		checkLiveCut(t, newScreen, steps, at, false)
	})
}

// imagesAt reports whether data leaves images, which are not saved.
func imagesAt(newScreen func() *Screen, data []byte) bool {
	s := newScreen()
	s.Write(data)
	return s.graphics != nil || s.alternate != nil && s.alternate.graphics != nil
}

func BenchmarkLiveScreen(b *testing.B) {
	s := NewScreen(200, 60)
	for i := range 60 {
		s.Write([]byte("\x1b[38;5;"))
		s.Write([]byte{'0' + byte(i%8), 'm'})
		for range 5 {
			s.Write([]byte("some ordinary shell output, 界 wide. "))
		}
		s.Write([]byte("\x1b[m\r\n"))
	}
	data, err := s.MarshalLive()
	if err != nil {
		b.Fatal(err)
	}
	b.Run("marshal", func(b *testing.B) {
		b.ReportAllocs()
		for b.Loop() {
			if _, err := s.MarshalLive(); err != nil {
				b.Fatal(err)
			}
		}
		b.ReportMetric(float64(len(data)), "bytes")
	})
	b.Run("restore", func(b *testing.B) {
		b.ReportAllocs()
		for b.Loop() {
			if _, err := RestoreLive(data, HistoryConfig{}); err != nil {
				b.Fatal(err)
			}
		}
		b.ReportMetric(float64(len(data)), "bytes")
	})
}
