package vt

import (
	"fmt"
	"strings"
	"testing"
)

// resizeBenchmarkScreen fills a 200x50 viewport with hard lines of the given
// length.
func resizeBenchmarkScreen(length int) *Screen {
	s := NewScreenWithHistory(200, 50, HistoryConfig{MaxRows: 1000, MaxBytes: 1 << 24})
	for i := range 49 {
		s.Write(fmt.Appendf(nil, "%02d%s\r\n", i, strings.Repeat("x", length-2)))
	}
	s.ClearDamage()
	return s
}

func (s *Screen) benchmarkRestore(template *buffer) {
	s.buffer = template.clone()
	s.frame = s.buffer.frame
	s.Row, s.Col = 49, 0
}

// BenchmarkScreenResizeOnce measures one resize of a full screen. Restoring the
// screen is outside the timer.
func BenchmarkScreenResizeOnce(b *testing.B) {
	cases := []struct {
		name                  string
		length, width, height int
		history               bool
	}{
		{name: "wide-to-narrow-history", length: 190, width: 80, height: 50, history: true},
		{name: "wide-to-narrow", length: 190, width: 80, height: 50},
		{name: "short-lines-narrow", length: 40, width: 80, height: 50},
		{name: "grow", length: 190, width: 240, height: 50},
		{name: "height-only", length: 190, width: 200, height: 30},
	}
	for _, tc := range cases {
		b.Run(tc.name, func(b *testing.B) {
			s := resizeBenchmarkScreen(tc.length)
			if !tc.history {
				s.history = nil
			}
			template := s.buffer.clone()
			b.ReportAllocs()
			for b.Loop() {
				b.StopTimer()
				s.benchmarkRestore(template)
				if tc.history {
					// The restored rows keep their IDs, which a used history refuses.
					s.history = NewHistory(HistoryConfig{MaxRows: 1000, MaxBytes: 1 << 24})
				}
				b.StartTimer()
				s.Resize(tc.width, tc.height)
			}
		})
	}
}

// BenchmarkScreenResizeDrag narrows a full screen one column step at a time and
// widens it again, as dragging a window edge does.
func BenchmarkScreenResizeDrag(b *testing.B) {
	for _, length := range []int{60, 190} {
		b.Run(fmt.Sprintf("line-%d", length), func(b *testing.B) {
			s := resizeBenchmarkScreen(length)
			s.history = nil
			template := s.buffer.clone()
			b.ReportAllocs()
			for b.Loop() {
				b.StopTimer()
				s.benchmarkRestore(template)
				s.Resize(200, 50)
				b.StartTimer()
				for width := 195; width >= 80; width -= 5 {
					s.Resize(width, 50)
				}
				for width := 85; width <= 200; width += 5 {
					s.Resize(width, 50)
				}
			}
		})
	}
}
