# Controls

Call these on a `Node`, inside the view function, every frame. To install and
run a first window, see the [README](../README.md).

The public types are aliases, so `go doc` lists their methods only here:

```sh
go doc bnema.dev/libnefer/gui/internal/ui.Node   # also .Frame, .Rows, .Menu, ...
```

Import `bnema.dev/libnefer/gui`, never the internal package.

## Which call

| Call | What it does | Reports |
|---|---|---|
| `Text`, `TextInt`, `Heading` | Text | |
| `TextWidth` | Measures a text, to shorten it yourself | width |
| `Spans` | Text with colored parts | |
| `Image`, `Icon`, `Separator`, `Spacer` | Picture or `Video`, empty styled box, line, space | |
| `Row`, `Column`, `Box`, `Stack`, `Scroll` | Containers, see [layout](layout.md) | |
| `Button` | Push button | `Activated` |
| `Pressable` | Makes any content clickable and draggable | `PressEvent` |
| `Checkbox`, `Switch` | Toggles a `*bool` | `Changed` |
| `Radio` | Sets a `*string` to its option | `Changed` |
| `Slider` | Edits a `*float64` | `Changed` |
| `Number` | Numeric field with − and + on a `*float64` | `Changed` |
| `Input`, `Textarea` | Edits a `*string` | `Changed`, `Submitted` |
| `Masked` | Bullets for a secret you keep yourself | |
| `Select` | Drop-down on a `*string` | `Changed` |
| `MenuButton`, `ContextMenu` | Menus | `ItemEvent.Activated` |
| `Tabs`, `Tab`, `TabPanel` | Tabbed views | `Changed` |
| `Progress`, `ProgressIndeterminate` | Progress bar | |
| `Alert` | Info, success, warning or error banner | `Dismissed` |
| `List`, `ListItem` | Selectable list | `Changed`, `Activated` |
| `VirtualList` | List that builds only visible rows | `Changed`, `Activated`, `Press` |
| `Table` | Virtual rows with sortable, resizable columns | `Changed`, `Activated`, `SortChanged`, `Resized` |
| `Tree`, `TreeItem`, `TreeBranch` | Tree | `Changed`, `Activated`, `Toggled` |
| `SplitPane` | Two panes and a splitter | `Changed` |
| `Cells` | Character grid, such as a terminal | `CellArea` |
| `Frame.Dialog` | Modal dialog | |
| `Frame.Layer` | Overlay, see [layout](layout.md) | `Dismissed` |
| `Frame.Keys` | Unused key presses, for shortcuts | `[]KeyPress` |

Events are snapshots: query them as often as you like.

## Options

| Option | Use |
|---|---|
| `Key` | Identity among siblings |
| `ID`, `Class`, `Inline` | [CSS](css.md). Prefer `Class`: `Inline` parses on every call |
| `RequestFocus` | Takes the focus. Pass true for one frame only, or it traps the focus |
| `Tooltip` | Hover text |
| `Disabled` | Interactive controls only |
| `Focusable` | `Pressable` and `SplitPane` |
| `Placeholder`, `Password` | Editors |
| `Open` | Menus and `Select`: you own the open state |
| `NoKeyScroll` | Leave navigation keys to the app |
| `ClickThrough` | Containers that only decorate: the pointer goes to what is under them |

## Lists and tables

You own the selection. `List` and `Tree` take a `*Selection` (string values);
`VirtualList` and `Table` take an `*IndexSelection`. Set `Multiple: true` for
multi-selection.

```go
list, ev := root.List(&m.files)
for _, name := range m.names {
	list.ListItem(name).Text(name)
}
if v, ok := ev.Activated(); ok { // Enter or double click
	m.opened = v
}

rows := root.VirtualList(len(m.lines), 20, &m.sel, gui.Inline("height: 300px"))
for i := rows.First(); i < rows.Last(); i++ {
	rows.Row(i).Text(m.lines[i])
}

t := root.Table(m.cols, &m.sort, len(m.names), 24, &m.sel)
if t.SortChanged() {
	m.resort()
}
for i := t.First(); i < t.Last(); i++ {
	t.Row(i).Cell().Text(m.names[i])
}
```

Scroll rows with `ScrollTo`, `ScrollBy` and `RevealText` on `Rows`.

`gui.Blocks` puts content of any height between virtual rows. Blocks alone,
with a short empty row before each as spacing, make a virtual list of prose.

`TextDrag.Track` selects text with the mouse across rows and across blocks that
set `Block.Text`. Mark each text with `TextOffset`.

## Menus

```go
if menu, open := root.MenuButton("File"); open {
	if menu.Item("Open").Activated() {
		m.open()
	}
	if sub, ok := menu.Submenu("Recent"); ok {
		sub.Item("notes.txt")
	}
	menu.Separator()
	menu.Item("Quit", gui.Disabled(true))
}
```

`ContextMenu` returns the same `Menu`, but only on a `Pressable`.

## Dialog

```go
if d, ok := f.Dialog(&m.about); ok {
	d.Text("About")
	if d.Button("Close").Activated() {
		m.about = false
	}
}
```

Escape also closes it. A press on the backdrop does not.

## Split pane

```go
left, right, _ := root.SplitPane(gui.Horizontal, &m.width, 120, 600)
left.Text("files")
right.Text("editor")
```

## Spans

```go
// m.spans = []gui.Span{{Start: 0, End: 4, Class: "keyword"}}
root.Spans(m.line, m.spans, gui.Class("code"))
```

```css
text.code span.keyword { color: #cf222e; }
```

Build spans when the text changes, not in the view. Only `color` and
`background-color` apply.

## Cells

```go
area := root.Cells(&m.grid, gui.Inline("flex-grow: 1"))
m.cols, m.rows = area.Cols, area.Rows
```

Keep the same `*CellGrid` across frames, and call `Renderer.Invalidate` after
you change it. See [text look](runtime.md#text-look) for `CellGrid.Text`.

## Pitfalls

- Without `Key`, position and type identify a control. Key reorderable ones, or
  focus and editor state move to a neighbor.
- Never keep a `Node`, `Menu`, `Rows` or `Table` after the view returns.
- Unbuilt virtual rows and hidden tab panels lose focus, caret and undo history.
  Keep values in your model.
- Give a `VirtualList` or `Cells` node a size in CSS.
- The `label` of `Input`, `Textarea` and `Select` is not painted. Add a `Text`.
- Checkbox, radio and switch draw in `padding-left`; slider and progress rails
  in `padding-bottom`. A `padding` shorthand can hide a rail or put an
  indicator under its label.
- Copy, paste and input methods need `RendererConfig.Clipboard` and `IME`.
- Apply `Output.Cursor` yourself, or the pointer never changes.
- Tooltips, submenu delays and animations need a loop that honors
  `Renderer.Deadline`.
- `Keys` is empty while a menu or dialog is open.
