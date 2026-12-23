package layout

// Divider is the geometry of a single gap between two sibling panes in a Split
// node. Dir mirrors the owning Split's Dir: Horizontal produces a
// vertical divider rect Metrics.Gap wide; Vertical produces a horizontal
// divider rect Metrics.Gap high.
type Divider struct {
	Rect Rect
	Dir  SplitDir
}

// SolveWithDividers behaves like Solve but also returns the gaps between
// sibling panes. Both come from the same traversal, so a divider can never sit
// anywhere but in the gap Solve left for it. Leaf and Stack nodes contribute no
// dividers, and
// neither does a Split solved with a zero Gap.
func SolveWithDividers(root *Node, area Rect, m Metrics) ([]Placement, []Divider, bool) {
	return solveArea(root, area, m, true)
}

// dividerBetween returns the gap splitChildRects left after prev
// inside parent.
func dividerBetween(dir SplitDir, parent, prev Rect, gap int) Divider {
	if dir == Horizontal {
		return Divider{Rect: Rect{X: prev.X + prev.Width, Y: parent.Y, Width: gap, Height: parent.Height}, Dir: Horizontal}
	}
	return Divider{Rect: Rect{X: parent.X, Y: prev.Y + prev.Height, Width: parent.Width, Height: gap}, Dir: Vertical}
}
