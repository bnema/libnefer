# CSS

`gui` reads a small CSS dialect, not browser CSS. Load a file with
`RendererConfig.Styles` (a path), or pass CSS text to `Renderer.SetStyles`.

**Invalid CSS is skipped silently.** If a rule has no effect, check it against
this page.

## Selectors

| Supported | Example |
|---|---|
| Type, class, ID, compound | `button`, `.code`, `#save`, `button.dismiss` |
| Descendant, child, list | `app text`, `alert > text`, `row, column` |
| State | `:hover`, `:active`, `:focus`, `:focus-visible`, `:disabled`, `:checked` |

`:checked` matches a ticked checkbox or switch, and a selected radio, tab, list
item or row.

## Cascade and values

- `!important` beats normal declarations. Otherwise inline beats your sheet,
  which beats the built-in one; then specificity, then order.
- `inherit`, `initial`, `unset`, `--name` and `var(--name, fallback)` work.
- Write value keywords in lower case.
- Lengths: `px` (logical), `%`, `em`, `rem`, and unitless `0`.
- Colors: named, `transparent`, `currentColor`, `#rgb`, `#rgba`, `#rrggbb`,
  `#rrggbbaa`, `rgb()`, `rgba()`, `hsl()`, `hsla()`.

## Properties

`L` is a length of 0 or more, `S` a signed length, `C` a color, `N` a number of
0 or more. Box shorthands take 1 to 4 values: top, right, bottom, left.
*Inherited* properties pass to descendants; the others do not.

| Property | Values | Initial | Inherited |
|---|---|---|---|
| color | C | black | yes |
| opacity | 0 to 1 | 1 | no |
| background-color, background (color only) | C | transparent | no |
| border-{top,right,bottom,left}-width | L | 0 | no |
| border-{top,right,bottom,left}-style | `none`, `solid` | none | no |
| border-{top,right,bottom,left}-color | C | currentColor | no |
| border-width, border-style, border-color | 1 to 4 values | as above | no |
| border, border-{top,right,bottom,left} | width, style, color, any order | 0 none currentColor | no |
| border-{top-left,top-right,bottom-right,bottom-left}-radius, border-radius | L (shorthand 1–4, no `/`) | 0 | no |
| outline, outline-width, outline-style, outline-color | as border | 0 none currentColor | no |
| outline-offset | S, no `%` | 0 | no |
| box-shadow | `none`, or comma list of `[inset] x y [blur] [spread] [color]` | none | no |
| margin, margin-{top,right,bottom,left} | S or `auto` | 0 | no |
| padding, padding-{top,right,bottom,left} | L | 0 | no |
| width, height, min-width, min-height, max-width, max-height | L or `auto` | auto | no |
| box-sizing | `content-box`, `border-box` | content-box | no |
| display | `block`, `flex`, `none` | block | no |
| flex-direction | `row`, `column` | row | no |
| flex-wrap | `nowrap`, `wrap` | nowrap | no |
| flex-grow, flex-shrink | N | 0, 1 | no |
| flex-basis | L or `auto` | auto | no |
| flex | `none`, `auto`, or `grow [shrink] [basis]` | 0 1 auto | no |
| gap, row-gap, column-gap | L (gap: row then column) | 0 | no |
| justify-content | `flex-start`, `flex-end`, `center`, `space-between`, `space-around`, `space-evenly` | flex-start | no |
| align-items, align-self | `stretch`, `flex-start`, `flex-end`, `center`; self also `auto` | stretch, auto | no |
| overflow, overflow-x, overflow-y | `visible`, `hidden`, `scroll`, `auto` | visible | no |
| font-family | comma list of names, quoted or not | sans-serif | yes |
| font-size | L | 16px | yes |
| font-weight | `normal`, `bold`, 100 to 900 by 100 | 400 | yes |
| font-style | `normal`, `italic`, `oblique` | normal | yes |
| line-height | `normal`, number or L | normal | yes |
| text-align | `start`, `end`, `left`, `right`, `center` | start | yes |
| white-space | `normal`, `nowrap`; editors ignore it | normal | yes |
| letter-spacing | `normal` or S, no `%` | normal | yes |
| cursor | `auto`, `default`, `pointer`, `text`, `not-allowed`, `col-resize`, `row-resize` | auto | yes |
| accent-color | C; checkbox, radio, switch, slider, progress | #3584e4 | yes |
| scrollbar-width | `auto`, `thin`, `none` (no bar) | auto | no |
| scrollbar-color | `auto`, or thumb and track colors | auto | yes |
| transition | `none`, or comma list of `property time [curve] [delay]` | none | no |
| --* | any tokens | none | yes |

A column flex item does not shrink below its content, unless it scrolls, clips
or is an editor. Give an item that wraps a scroller `min-height: 0`, so that the
scroller takes the overflow.

## Transitions

```css
button { transition: background-color 120ms ease-out, box-shadow 200ms; }
```

- Properties: `color`, `background-color`, `border-color`, `outline-color`,
  `accent-color`, `opacity`, `border-radius`, `box-shadow`, and `all` of these.
- Curves: `linear`, `ease`, `ease-in`, `ease-out`, `ease-in-out`,
  `cubic-bezier()`, `steps(n)`, and `spring(bounce)` with a bounce from -1 to 1.
- What moves, comes or goes is animated [from Go](motion.md).

## Not supported

`*`, attribute, sibling, `:not()` and pseudo-element selectors; nesting and
at-rules (`@media`); `calc`, `min`, `max`, `clamp` and viewport units; grid,
positioning, `z-index`, transforms, `@keyframes`, background images,
`direction` and `revert`. Rounded corners do not round `overflow` clips.

## Element types

| Calls | Types |
|---|---|
| `Root` | `app` |
| Containers | `row`, `column`, `box`, `stack` (children overlap), `scroll`, `header`, `nav`, `main`, `section`, `aside`, `footer`; `Element` takes any name |
| Content | `text`, `span` (`Spans`, `color` and `background-color` only), `heading`, `image`, `icon`, `separator`, `spacer`, `cells` |
| Controls | `button`, `pressable`, `checkbox`, `radio`, `switch`, `slider`, `input`, `textarea`, `progress` |
| Number | `number` with `input`, `stepper` |
| Tabs | `tabs`, `tab`, `tabpanel` |
| Alert | `alert.info` (or `.success`, `.warning`, `.error`) with `text.title`, `button.dismiss` |
| Overlays | `layer`, `backdrop`, `dialog`, `tooltip` |
| Menus | `menubutton`, `select`, `menu`, `menuitem` (`:hover` when highlighted), `menuseparator`, `menuarrow` |
| Split pane | `splitpane.horizontal` (or `.vertical`), `splitfirst`, `splitter`, `splitsecond` |
| Lists | `list`, `listitem`, `virtuallist`, `vlcontent`, `vlspacer`, `vlrow`, `vlblock` |
| Tree | `tree`, `treeitem`, `treerow`, `treetoggle`, `treegroup` |
| Table | `table`, `tablehead`, `columnheader`, `sortindicator`, `colresizer`, `tablebody`, `tablerow`, `cell` |

The library also sets `.even` on panes of a `SplitPane` without a size,
`.sortable` on sortable headers, and `.last` on the last header and cells.

The [built-in sheet](../internal/css/ua.css) styles these types; your rules
override it. Menus, dialogs and tooltips inherit from `app`, so define custom
properties there.
