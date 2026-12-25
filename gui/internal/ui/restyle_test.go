package ui

import (
	"image/color"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestSetStyles(t *testing.T) {
	h := newCellsHarness(t)
	h.r.Resize(320, 200, 1)
	require.True(t, h.render(t))
	h.follow(t)
	require.False(t, h.render(t))
	small := h.area.Height
	require.NoError(t, h.r.SetStyles(`app { display: flex; flex-direction: column; height: 100%; } nonsense { cells { flex-grow: 1; font-family: "Noto Sans"; font-size: 32px; }`))
	require.True(t, h.render(t), "no frame after SetStyles")
	require.NoError(t, h.r.SetStyles(`app { display: flex; flex-direction: column; height: 100%; } cells { nonsense: 1; flex-grow: 1; font-family: "Noto Sans"; font-size: 32px; }`))
	for h.render(t) {
	}
	require.Greater(t, h.area.Height, 1.8*small)
	_, waits := h.r.Deadline()
	require.False(t, waits)
	require.False(t, h.render(t), "a further frame")
	require.NoError(t, h.r.Close())
	require.ErrorIs(t, h.r.SetStyles(""), errClosed)
}

func TestSetTextLookRequestsOneFrame(t *testing.T) {
	h := newCellsHarness(t)
	h.r.Resize(320, 200, 1)
	require.True(t, h.render(t))
	h.follow(t)
	look := TextLook{Thickness: 1, Backdrop: color.NRGBA{A: 255}, Hint: true}
	h.r.SetTextLook(look)
	require.True(t, h.render(t))
	require.False(t, h.render(t))
	h.r.SetTextLook(look)
	require.False(t, h.render(t), "the look did not change")
}

func TestRendererHasFamily(t *testing.T) {
	h := newCellsHarness(t)
	require.True(t, h.r.HasFamily("noto sans"))
	require.True(t, h.r.HasFamily("system-ui"))
	require.False(t, h.r.HasFamily("Noto Sanz"))
}
