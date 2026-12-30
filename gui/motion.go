package gui

import (
	"bnema.dev/libnefer/gui/internal/ui"
	"bnema.dev/libnefer/gui/motion"
)

// Motion is how a Renderer animates: RendererConfig.Motion and
// Renderer.SetMotion.
type Motion = ui.Motion

// The options below animate an element. The layout never waits for them: the
// element has its new place at once, for the input too, and only its picture
// moves. Give the element a Key, by which the next frame knows it. Frame.Animate
// moves a number of the application, and Frame.Clock is the time for it.
type motionOption = ui.MotionOption

// Transition is how an element comes when it was not in the last frame, and goes
// when it is not in the next one. It is not played when its parent comes or goes
// with it. An element that is back while it still goes turns around.
func Transition(t motion.Transition) motionOption { return ui.Transition(t) }

// Leaving is how the animated children of a container that go away in this frame do
// so, instead of the Out of their own Transition: for what is known only then, such
// as the direction of a change of page.
func Leaving(p motion.Phase) motionOption { return ui.Leaving(p) }

// Glide moves an element to its new place in its parent, instead of jumping there.
// Its new size shows at once.
func Glide(t motion.Timing) motionOption { return ui.Glide(t) }

// Morph is Glide with the size: the picture is stretched on the way. For what
// holds text, prefer Glide.
func Morph(t motion.Timing) motionOption { return ui.Morph(t) }

// Shared makes an element that appears take over from the one with the same key
// that goes away in the same frame: it starts at its place, with its size, and
// fades in over it.
func Shared(key string, t motion.Timing) motionOption { return ui.Shared(key, t) }

// Look draws an element, with all it holds, as one picture with that look. It
// goes together with the other options.
func Look(l motion.Look) motionOption { return ui.Look(l) }
