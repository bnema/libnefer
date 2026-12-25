package ui

import (
	"testing"

	"bnema.dev/libnefer/gui/internal/render"
	"bnema.dev/libnefer/gui/internal/text"
	"github.com/stretchr/testify/require"
)

// Text of any size leaves the renderer able to draw the next styles.
func TestHugeFontSizes(t *testing.T) {
	p, err := render.NewPreparer(1024, 4)
	require.NoError(t, err)
	r, err := newRenderer(RendererConfig{}, &preparing{p: p}, text.DirectorySource("../../testdata/fonts"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = r.Close() })
	r.Resize(300, 200, 1)
	value := ""
	grid := CellGrid{Cols: 2, Rows: 1, Cells: []Cell{{Rune: 'x'}, {Rune: 0x253c}}}
	var out Output
	for _, size := range []string{"1500px", "4000px", "5000px", "100000000px", "16px"} {
		require.NoError(t, r.SetStyles("app { font-size: "+size+"; } cells { height: 100px; }"))
		drawn := 0
		for range 5 {
			ok, err := r.Render(&out, &value, func(f *Frame, v *string) {
				root := f.Root()
				root.Text("Hi")
				root.Input("name", v, Key("name"), Placeholder("hint"))
				root.Cells(&grid)
			})
			require.NoError(t, err, size)
			if ok {
				drawn++
			}
		}
		require.Positive(t, drawn, size)
		require.Less(t, drawn, 5, "%s: frames do not stop", size)
	}
	keys := drawnKeys(t, r)
	require.NotEmpty(t, keys)
	visible := 0
	for _, key := range keys {
		place, ok := p.Atlas.Peek(key)
		require.True(t, ok)
		if place.Page >= 0 { // not a space
			visible++
		}
	}
	require.GreaterOrEqual(t, visible, 6)
}
