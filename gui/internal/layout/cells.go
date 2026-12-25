package layout

import (
	"image/color"

	"bnema.dev/libnefer/gui/internal/text"
)

// CellAttrs are the text attributes of a cell.
type CellAttrs uint8

const (
	CellBold CellAttrs = 1 << iota
	CellItalic
	CellUnderline
	CellStrikethrough
)

// Cell is one character of a grid. A wide character sits in its left cell and
// is followed by a cell whose Rune is 0. A Bg with zero alpha paints nothing.
type Cell struct {
	Rune   rune
	Attrs  CellAttrs
	Fg, Bg color.NRGBA
}

// CellCursorShape is the shape of a grid cursor.
type CellCursorShape uint8

const (
	CellCursorNone CellCursorShape = iota
	CellCursorBar
	CellCursorUnderline
	CellCursorOutline
)

// CellCursor is painted over the cells. A block cursor is not a shape: swap the
// colors of its cell instead, so the character stays readable.
//
// Width is how many cells an underline or outline cursor covers from Col, 2 for
// a wide character; 0 means 1, and it stops at the last column. A bar cursor
// ignores it: it stays thin at the left edge of Col.
type CellCursor struct {
	Col, Row int
	Width    int
	Shape    CellCursorShape
	Color    color.NRGBA
}

// CellGrid is a grid of Cols by Rows cells in row-major order. The frame that
// draws it borrows Cells until the next view call.
type CellGrid struct {
	Cols, Rows int
	Cells      []Cell
	Cursor     CellCursor
	Text       TextLook
	// BoldWeight is the font weight of CellBold cells, 1 to 1000; 0 means 700.
	// Other cells have the CSS font-weight of the node.
	BoldWeight int
}

// TextLook is how characters are drawn. The zero value blends them in sRGB with
// the shapes of the font.
type TextLook struct {
	// Thickness goes from 0, blending the edges of characters in sRGB, to 1,
	// blending them in linear light: light text on dark gets heavier and dark
	// text on light thinner. From 1 to 2 all text gets heavier.
	Thickness float64
	// Backdrop is the color behind the text, where the cells of a grid have no
	// Bg. Thickness needs it; its alpha is ignored.
	Backdrop color.NRGBA
	// Hint fits the height of letters, digits and punctuation to whole physical
	// pixels, which sharpens their horizontal strokes. Widths do not change.
	Hint bool
}

// CellPaint is the payload of a "cells" command. Size is the logical font size.
// With SetLineHeight, cells are LineHeight logical pixels high instead of the
// line height of the font.
type CellPaint struct {
	Grid *CellGrid
	Font *text.CellFont
	Size float64

	LineHeight    float64
	SetLineHeight bool
}

// Metrics returns the size of the cells in physical pixels.
func (c *CellPaint) Metrics(scale float64) text.CellMetrics {
	m := c.Font.Metrics(c.Size * scale)
	if c.SetLineHeight {
		m = m.WithHeight(c.LineHeight * scale)
	}
	return m
}
