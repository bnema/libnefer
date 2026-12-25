package gui

import (
	"bnema.dev/libnefer/gui/internal/layout"
	"bnema.dev/libnefer/gui/internal/ui"
)

// CellGrid is a grid of characters drawn by Node.Cells, such as a terminal
// screen: Cols by Rows cells in row-major order and an optional cursor. Grids
// share a bounded glyph cache, so a screen with thousands of distinct characters
// can leave some of them undrawn, in other grids too.
type CellGrid = ui.CellGrid

// TextLook is how characters are drawn: those of a CellGrid, set by its Text
// field, or all other text, set by RendererConfig.Text and Renderer.SetTextLook.
// Box drawing characters of a grid ignore it.
//
// Thickness goes from 0, blending in sRGB, to 1, blending in linear light; from
// 1 to 2 all text gets heavier. It needs Backdrop, the color under the text.
// Hint fits letters, digits and punctuation to whole pixels. Layout and widths
// never depend on the look.
type TextLook = ui.TextLook

// Cell is one character of a CellGrid with its attributes and colors. A wide
// character sits in its left cell, followed by a cell whose Rune is 0.
type Cell = ui.Cell

// CellArea is the cell size and the number of cells that fit, returned by
// Node.Cells. At maps a pointer position to a cell.
type CellArea = ui.CellArea

// CellAttrs are the text attributes of a Cell.
type CellAttrs = ui.CellAttrs

// Cell attributes.
const (
	CellBold          = layout.CellBold
	CellItalic        = layout.CellItalic
	CellUnderline     = layout.CellUnderline
	CellStrikethrough = layout.CellStrikethrough
)

// CellCursor is a cursor painted over the cells of a CellGrid. Set Width to 2 on
// a wide character, so that an underline or outline covers both of its cells; 0
// means 1.
type CellCursor = ui.CellCursor

// CellCursorShape is the shape of a CellCursor. For a block cursor, swap the
// colors of its cell instead, or of both cells of a wide character.
type CellCursorShape = ui.CellCursorShape

// Cell cursor shapes.
const (
	CellCursorNone      = layout.CellCursorNone
	CellCursorBar       = layout.CellCursorBar
	CellCursorUnderline = layout.CellCursorUnderline
	CellCursorOutline   = layout.CellCursorOutline
)
