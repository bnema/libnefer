# Terminal images

`vt` reads static images sent with the Kitty graphics protocol, as
`kitten icat --transfer-mode=stream image.png` does.
[Back to the README](../README.md).

## Supported

- PNG, RGB and RGBA, sent in the terminal stream, in chunks, optionally with zlib.
- Transmit, display, place, query and delete.
- Cropping, sizing in cells, pixel offsets and z-index.

## Not supported

- File and shared-memory transfers.
- Animation and composition.
- Relative placements.
- Deletion by position or z-index: only `d=i`, `I`, `n`, `N`, `a` and `A` work.
- Unicode placeholders: `U=1` is ignored and the image is placed normally.
- Rescaling images on resize. See `Screen.Resize`.

## Read the images

Give the screen its pixel size with `SetGeometry`. Without it, every image lands
at the top left and does not scroll. When the terminal size changes, call
`SetGeometry` instead of `Resize`, which keeps the old pixel size.

```go
package main

import (
	"fmt"

	"bnema.dev/libnefer/vt"
)

func main() {
	screen := vt.NewScreen(80, 24)
	screen.SetGeometry(vt.Geometry{Cols: 80, Rows: 24, PixelWidth: 640, PixelHeight: 384})
	screen.Write([]byte("\x1b_Ga=T,f=24,s=1,v=1;/wAA\x1b\\")) // one red pixel

	images := screen.GraphicsSnapshot() // nil until a graphics command arrives
	if images == nil {
		return
	}
	for _, p := range images.Placements() { // bottom layer first
		asset, ok := images.Asset(p.AssetID())
		if !ok {
			continue
		}
		// Draw the Source part of asset.Encoded() into Destination.
		fmt.Println(asset.Format(), asset.Width(), asset.Height(), p.Source(), p.Destination())
	}
}
```

To render a captured byte stream to a PNG, run this from `vt/`:

```sh
go run ./cmd/graphics-harness -input internal/graphicsharness/testdata/demo.apc \
  -output /tmp/demo.png -cols 4 -rows 4 -pixel-width 4 -pixel-height 4 -scale 64
```
