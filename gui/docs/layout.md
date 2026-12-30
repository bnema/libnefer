# Layout

Layout is a subset of CSS in logical pixels. [CSS](css.md) lists the properties.

## Containers

| Node | Children are |
|---|---|
| `Box`, root, `Header`, `Main`, ... | stacked top to bottom, full width |
| `Row` | a flex row |
| `Column` | a flex column |
| `Stack` | drawn on top of each other, the last one in front |
| `Scroll` | stacked top to bottom, clipped and scrollable |

`display: flex` turns any container into a flex container, and `display: none` removes a subtree.

## Sizing

- Width fills the parent in a block; height fits the content. Images keep their own size.
- `px`, `%`, `em` and `rem` work. A percentage height needs a parent whose height is set, else it counts as `auto`: start with `height: 100%` on the root.
- Flex supports `flex-grow`, `flex-shrink`, `flex-basis`, `flex-wrap`, `gap`, `justify-content`, `align-items` and `align-self`.
- Items stretch across the row or column by default.
- In a row, text shrinks and wraps. Use `white-space: nowrap` or `flex-shrink: 0` to stop it.
- `Spacer` with `flex-grow: 1` pushes what follows to the end.

## Scrolling

A `Scroll` scrolls only when something bounds its height. `overflow: auto` or `scroll` does the same on any container; `hidden` only clips. For long lists, use `VirtualList` or `Table` (see [controls](controls.md)).

```go
root := f.Root(gui.Inline("display:flex;flex-direction:column;height:100%"))
root.Text("Header")
body := root.Scroll(gui.Key("body"), gui.Inline("flex-grow:1"))
```

In a column, a child does not shrink below its content unless it clips. If the `Scroll` sits inside another `Column`, give that column `min-height: 0`.

## Stack

Call `Rect(x, y, w, h)` on a direct child to place it inside the stack. With a `Rect` in a `display: flex` stack, `Render` returns an error.

## Layers and anchors

`Frame.Layer` adds an overlay above the root, for popups and floating panels. Call it after `Root`. Menus, dialogs and tooltips have their own [controls](controls.md).

```go
root := f.Root()
opener := root.Box(gui.Key("opener"))
if opener.Button("Details", gui.Key("details")).Activated() {
	m.open = true
}
if m.open {
	layer, ev := f.Layer(gui.Key("popup"))
	layer.Box(gui.Class("popup")).Anchor(opener, gui.SideBelow, 4).Text("Hello")
	if ev.Dismissed() {
		m.open = false
	}
}
```

- Layers cover the window, inherit root CSS and stack in call order. Empty areas let the pointer through.
- Place children with `Rect`, `Anchor` (next to a node built earlier) or `AnchorPoint` (next to a point).
- An anchored node flips to the other side when it lacks room, and stays inside the window.
- A press outside, or Escape on the top layer, reports `Dismissed`. A press on the anchor node counts as inside.
- To close a layer, stop calling `Layer`.
- Layers do not count in the root's size or in `Measure`. An overflow clip on the root clips them.
- If you use `SetInputRects`, include the layer's area.

## Limits

- No grid, positioning, `z-index` or `align-content`. To move or scale a picture, see [motion](motion.md).
- No baseline alignment and no margin collapsing.
- With a tree deeper than 256 levels, `Render` returns an error.
