package kittygraphics

import (
	"encoding/binary"
	"hash/crc32"
	"testing"

	"github.com/stretchr/testify/require"
)

// pngHeader is a PNG with only a header: its size and type are known, and
// decoding it fails.
func pngHeader(width, height uint32, depth, colour byte) []byte {
	ihdr := []byte("IHDR")
	ihdr = binary.BigEndian.AppendUint32(ihdr, width)
	ihdr = binary.BigEndian.AppendUint32(ihdr, height)
	ihdr = append(ihdr, depth, colour, 0, 0, 0)
	out := []byte("\x89PNG\r\n\x1a\n")
	out = binary.BigEndian.AppendUint32(out, 13)
	out = append(out, ihdr...)
	return binary.BigEndian.AppendUint32(out, crc32.ChecksumIEEE(ihdr))
}

// The decoder keeps 8 bytes per pixel for a 16-bit PNG: the memory limit must
// count them before decoding.
func TestPNGMemoryLimitCountsThePixelDepth(t *testing.T) {
	const (
		grey, rgb, rgba = 0, 2, 6
		side            = 64
	)
	limits := normalizeLimits(Limits{MaxDecodedBytes: side * side * 4})
	for name, tc := range map[string]struct {
		depth, colour byte
		want          error
	}{
		"8-bit RGBA":  {8, rgba, ErrInvalidPNG}, // within the limit: refused by the decoder
		"8-bit RGB":   {8, rgb, ErrInvalidPNG},
		"16-bit RGBA": {16, rgba, ErrPayloadTooLarge},
		"16-bit RGB":  {16, rgb, ErrPayloadTooLarge},
		"16-bit grey": {16, grey, ErrInvalidPNG}, // 2 bytes per pixel
	} {
		t.Run(name, func(t *testing.T) {
			_, _, err := imageGeometry(pngHeader(side, side, tc.depth, tc.colour), FormatPNG, Controls{}, limits)
			require.ErrorIs(t, err, tc.want)
		})
	}
}
