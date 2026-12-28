package gui_test

import (
	"os"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"bnema.dev/libnefer/gui"
)

func TestDrawRenderer(t *testing.T) {
	font, err := os.ReadFile("guitest/NotoSans-Regular.ttf")
	require.NoError(t, err)
	r, err := gui.NewDrawRenderer(gui.RendererConfig{}, map[string][]byte{"noto.ttf": font})
	require.NoError(t, err)
	t.Cleanup(func() { assert.NoError(t, r.Close()) })
	r.Resize(320, 200, 1)

	view := func(f *gui.Frame, label *string) {
		f.Root(gui.Inline("height:100%;background:#202020;color:#ffffff")).Text(*label)
	}
	frames := []struct {
		name, label string
		uploads     bool // the atlas gets new glyphs
	}{
		{name: "first frame", label: "abc", uploads: true},
		{name: "same glyphs", label: "abc"},
		{name: "a new glyph", label: "abd", uploads: true},
	}
	var out gui.Output
	for _, tt := range frames {
		t.Run(tt.name, func(t *testing.T) {
			label := tt.label
			r.Invalidate()
			ok, err := r.Render(&out, &label, view)
			require.NoError(t, err)
			require.True(t, ok)
			assert.Equal(t, 4, out.List.Count, "the background and three glyphs")
			assert.Len(t, out.List.Instances, out.List.Count*gui.DrawVec4s*16)
			assert.Equal(t, tt.uploads, len(out.List.Uploads) > 0)
			for _, u := range out.List.Uploads {
				assert.Len(t, u.Pixels, u.Width*u.Height)
			}
		})
	}
}
