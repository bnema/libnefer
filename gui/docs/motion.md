# Motion

The layout never waits for an animation: an element has its new place at once, for the input too, and only its picture moves. Frames stop when nothing moves.

## Come and go

```go
pop := motion.Transition{
	In:  motion.Phase{Effect: motion.Combine(motion.Fade(), motion.Scale(0.95)), Timing: motion.Spring(300*time.Millisecond, 0.1)},
	Out: motion.Phase{Effect: motion.Fade(), Timing: motion.Tween(120*time.Millisecond, motion.EaseOut)},
}
if m.open {
	root.Column(gui.Key("card"), gui.Transition(pop)).Text("Hello")
}
```

Give the element a `Key`. When it is not built any more, its last picture goes away, without input. Built again meanwhile, it turns around from where it is.

| Option | What it animates |
|---|---|
| `Transition` | An element that comes or goes, unless its parent does too |
| `Leaving` | On the parent: how its animated children go away in this frame |
| `Glide`, `Morph` | A new place in the parent; `Morph` stretches to the new size too |
| `Shared` | An element that takes over from another one with the same key |
| `Look` | Nothing by itself: opacity, place, size, cut and blur that you give |

`RendererConfig.Motion` has the transitions of menus, dialogs and tooltips.

## Effects

`Fade`, `Fly`, `Push`, `Slide`, `Wipe`, `Scale`, `Fold` and `Blur`; `Combine` puts several together and `From` moves the origin of a scale. An effect is a function, so you can write yours: `t` is 0 when the element is gone and 1 in its natural state.

```go
drop := func(t float64, b motion.Box) motion.Look {
	l := motion.Still
	l.Opacity, l.Y = t, (t-1)*b.H
	return l
}
```

## Timing

- `motion.Spring(duration, bounce)` keeps its speed when it is interrupted. Prefer it for what moves.
- `motion.Tween(duration, curve)` takes a curve such as `EaseIn`, `CubicOut`, `BackOut` or `BounceOut`, one of `CubicBezier`, or your own function.
- `After` adds a delay, to start elements one after the other.

## Numbers of your own

```go
// in the model: width motion.Value
w := f.Animate(&m.width, target, motion.Spring(300*time.Millisecond, 0))
```

`Launch` starts with a speed, such as that of a finger that lets go; pass it `Frame.Clock`.

## Colors and borders

Use the CSS [`transition`](css.md#transitions) property.

## Less motion

`Renderer.SetMotion(gui.Motion{Off: true})` shows every change at once. `Slow: 10` helps to look at the details. `go run ./motion` in [examples](../examples) has sliders for all of this.

## Pitfalls

- An animation of `Animate` or CSS calls the view in each frame; the options above do not.
- Text that is scaled or between two pixels is a little soft until it rests.
- A blur of a large area is slow on an integrated GPU, and one over 20 device pixels shows bands.
- What is laid out outside the window is not drawn, even when its look brings it inside.
- With `NewDrawRenderer`, nothing is blurred, and what overlaps in an element that fades shows through.
