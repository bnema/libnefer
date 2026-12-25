package vt

import (
	"fmt"

	"bnema.dev/libnefer/vt/graphics"
	"bnema.dev/libnefer/vt/protocol/kittygraphics"
)

// screenGraphicsState owns the protocol adapter and scene for one VT screen
// buffer. It is allocated only after the first Kitty graphics APC reaches the
// screen, so ordinary text writes do not pay for graphics state.
type screenGraphicsState struct {
	scene *graphics.Scene
	kitty *kittygraphics.Session
}

func newScreenGraphicsState() *screenGraphicsState {
	scene := graphics.NewScene(graphics.Limits{})
	return &screenGraphicsState{
		scene: scene,
		kitty: kittygraphics.NewSession(scene),
	}
}

func (g *screenGraphicsState) snapshot() *graphics.Snapshot {
	if g == nil || g.scene == nil {
		return nil
	}
	return g.scene.Snapshot()
}

// scroll is kittygraphics.Session.ScrollPlacements.
func (g *screenGraphicsState) scroll(dy, floor int64) {
	if err := g.kitty.ScrollPlacements(dy, floor); err != nil {
		panic(fmt.Errorf("scroll graphics placements: %w", err))
	}
}

// clearPlacements applies the full-screen erase policy (ED 2): the
// placements visible on screen are removed, those entirely in scrollback stay,
// and uploaded image data and mappings are kept. The protocol session owns those
// mappings, so the operation goes through Kitty's delete-all-visible command
// rather than mutating the scene directly.
func (g *screenGraphicsState) clearPlacements() {
	if g == nil || g.kitty == nil {
		return
	}
	g.kitty.AbortPendingUpload()
	_, _ = g.kitty.Process(kittygraphics.Command{Controls: kittygraphics.Controls{
		Action:    kittygraphics.ActionDelete,
		HasAction: true,
		Delete:    kittygraphics.DeleteAll,
		HasDelete: true,
		Quiet:     kittygraphics.QuietAll,
		HasQuiet:  true,
	}})
}

func (s *Screen) graphicsClearPlacements() {
	if s == nil {
		return
	}
	if s.graphics != nil {
		s.graphics.clearPlacements()
	}
	s.kittyPendingDisplay = nil
}

// graphicsDeleteScrollbackPlacements forgets the images entirely in scrollback.
// A pending upload and the image data are kept.
func (s *Screen) graphicsDeleteScrollbackPlacements() {
	if s.graphics == nil || s.graphics.kitty == nil {
		return
	}
	if err := s.graphics.kitty.DeleteScrollbackPlacements(); err != nil {
		panic(fmt.Errorf("delete scrollback placements: %w", err))
	}
}

func (s *Screen) abortKittyPendingDisplay() {
	if s == nil {
		return
	}
	s.kittyPendingDisplay = nil
	if s.graphics != nil && s.graphics.kitty != nil {
		s.graphics.kitty.AbortPendingUpload()
	}
}

func (s *Screen) abortAllKittyPending() {
	if s == nil {
		return
	}
	s.abortKittyPendingDisplay()
	if state := s.alternate; state != nil {
		state.kittyPendingDisplay = nil
		if state.graphics != nil && state.graphics.kitty != nil {
			state.graphics.kitty.AbortPendingUpload()
		}
	}
}

// GraphicsSnapshot returns an immutable snapshot of the active screen
// buffer's graphics scene, or nil before graphics has been used. The returned
// reference remains valid after subsequent Screen mutations. Placement
// destinations are pixels from the top left of the screen; see SetGeometry.
// A negative Y is above the screen.
func (s *Screen) GraphicsSnapshot() *graphics.Snapshot {
	if s == nil || s.graphics == nil {
		return nil
	}
	return s.graphics.snapshot()
}
