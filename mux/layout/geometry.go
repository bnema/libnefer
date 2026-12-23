package layout

import (
	"math"
	"sort"
)

// Solve returns deterministic pane placements for root inside area.
func Solve(root *Node, area Rect, m Metrics) ([]Placement, bool) {
	placements, _, ok := solveArea(root, area, m, false)
	return placements, ok
}

// solveArea is the single geometry traversal behind Solve and
// SolveWithDividers. Divider gaps are collected only when withDividers is set,
// so both callers share one weight- and minimum-aware pass and cannot drift.
func solveArea(root *Node, area Rect, m Metrics, withDividers bool) ([]Placement, []Divider, bool) {
	if !m.Valid() || root == nil || area.Width <= 0 || area.Height <= 0 {
		return nil, nil, false
	}
	minWidth, ok := minimumExtent(root, Horizontal, m)
	if !ok || area.Width < minWidth {
		return nil, nil, false
	}
	minHeight, ok := minimumExtent(root, Vertical, m)
	if !ok || area.Height < minHeight {
		return nil, nil, false
	}
	var out []Placement
	var dividers *[]Divider
	if withDividers {
		dividers = new([]Divider)
	}
	if !solve(root, area, m, &out, dividers) {
		return nil, nil, false
	}
	if dividers == nil {
		return out, nil, true
	}
	return out, *dividers, true
}

// solve appends the placements for n inside r. divs is nil when the caller does
// not need divider geometry.
func solve(n *Node, r Rect, m Metrics, out *[]Placement, divs *[]Divider) bool {
	switch n.Kind {
	case Leaf:
		if r.Width < m.MinWidth || r.Height < m.MinHeight {
			return false
		}
		*out = append(*out, Placement{ID: n.Leaf, Content: r})
		return true
	case Split:
		return solveSplit(n, r, m, out, divs)
	case Stack:
		return solveStack(n, r, m, out)
	default:
		return false
	}
}

func solveSplit(n *Node, r Rect, m Metrics, out *[]Placement, divs *[]Divider) bool {
	rects, ok := splitChildRects(n, r, m)
	if !ok {
		return false
	}
	for i, child := range n.Children {
		if i > 0 && divs != nil && m.Gap > 0 {
			*divs = append(*divs, dividerBetween(n.Dir, r, rects[i-1], m.Gap))
		}
		if !solve(child, rects[i], m, out, divs) {
			return false
		}
	}
	return true
}

func splitChildRects(n *Node, r Rect, m Metrics) ([]Rect, bool) {
	count := len(n.Children)
	if count == 0 {
		return nil, false
	}
	if count == 1 {
		return []Rect{r}, true
	}

	total := r.Width
	if n.Dir == Vertical {
		total = r.Height
	}
	// free is what the gaps and minimums leave of total. Taking them off one at a
	// time keeps every step within an int, however many children there are.
	free := total
	minimums := make([]int, count)
	weights := make([]float64, count)
	for i, child := range n.Children {
		minimum, ok := minimumExtent(child, n.Dir, m)
		if !ok {
			return nil, false
		}
		if i > 0 {
			free -= m.Gap
		}
		if free < minimum {
			return nil, false
		}
		free -= minimum
		minimums[i] = minimum
		weights[i] = effectiveWeight(child.Weight)
	}
	usable := total - (count-1)*m.Gap
	extents, ok := distribute(usable, minimums, weights)
	if !ok {
		return nil, false
	}

	rects := make([]Rect, count)
	x, y := r.X, r.Y
	for i, extent := range extents {
		if n.Dir == Horizontal {
			rects[i] = Rect{X: x, Y: r.Y, Width: extent, Height: r.Height}
			x += extent + m.Gap
			continue
		}
		rects[i] = Rect{X: r.X, Y: y, Width: r.Width, Height: extent}
		y += extent + m.Gap
	}
	return rects, true
}

func effectiveWeight(weight float64) float64 {
	if weight <= 0 || math.IsNaN(weight) || math.IsInf(weight, 0) {
		return 1
	}
	return weight
}

func minimumExtent(n *Node, axis SplitDir, m Metrics) (int, bool) {
	if n == nil {
		return 0, false
	}
	switch n.Kind {
	case Leaf:
		if axis == Horizontal {
			return m.MinWidth, true
		}
		return m.MinHeight, true
	case Stack:
		if len(n.Children) == 0 {
			return 0, false
		}
		for _, child := range n.Children {
			if child == nil || child.Kind != Leaf {
				return 0, false
			}
		}
		if axis == Horizontal {
			return m.MinWidth, true
		}
		return stackMinHeight(len(n.Children), m)
	case Split:
		if len(n.Children) == 0 {
			return 0, false
		}
		if n.Dir == axis {
			total := 0
			for i, child := range n.Children {
				minimum, ok := minimumExtent(child, axis, m)
				if !ok {
					return 0, false
				}
				gap := 0
				if i > 0 {
					gap = m.Gap
				}
				// A sum past an int, possible where int is 32 bits, fits no area.
				if minimum > math.MaxInt-total || gap > math.MaxInt-total-minimum {
					return 0, false
				}
				total += minimum + gap
			}
			return total, true
		}
		largest := 0
		for _, child := range n.Children {
			minimum, ok := minimumExtent(child, axis, m)
			if !ok {
				return 0, false
			}
			largest = max(largest, minimum)
		}
		return largest, true
	default:
		return 0, false
	}
}

// stackMinHeight is the height of count-1 title bars plus the smallest pane. It
// reports false when that height does not fit in an int.
func stackMinHeight(count int, m Metrics) (int, bool) {
	if count-1 > (math.MaxInt-m.MinHeight)/m.TitleHeight {
		return 0, false
	}
	return (count-1)*m.TitleHeight + m.MinHeight, true
}

// distribute allocates total integer units proportionally while respecting each
// child's minimum. It uses stable largest-remainder rounding after all
// constrained children have been pinned.
func distribute(total int, minimums []int, weights []float64) ([]int, bool) {
	if total < 0 || len(minimums) == 0 || len(minimums) != len(weights) {
		return nil, false
	}
	minimumTotal := 0
	for _, minimum := range minimums {
		if minimum < 0 {
			return nil, false
		}
		minimumTotal += minimum
	}
	if minimumTotal > total {
		return nil, false
	}

	allocations := make([]int, len(minimums))
	active := make([]bool, len(minimums))
	for i := range active {
		active[i] = true
	}
	remaining := total

	for {
		largest, sum := activeWeightScale(weights, active)
		var pinned []int
		for i := range active {
			if !active[i] {
				continue
			}
			quota := float64(remaining) * (effectiveWeight(weights[i]) / largest) / sum
			if quota < float64(minimums[i]) {
				pinned = append(pinned, i)
			}
		}
		if len(pinned) == 0 {
			break
		}
		for _, i := range pinned {
			allocations[i] = minimums[i]
			remaining -= minimums[i]
			active[i] = false
		}
	}

	largest, sum := activeWeightScale(weights, active)
	type remainder struct {
		index    int
		fraction float64
	}
	remainders := make([]remainder, 0, len(weights))
	allocated := total - remaining
	for i := range active {
		if !active[i] {
			continue
		}
		quota := float64(remaining) * (effectiveWeight(weights[i]) / largest) / sum
		whole := int(math.Floor(quota))
		allocations[i] = whole
		allocated += whole
		remainders = append(remainders, remainder{index: i, fraction: quota - float64(whole)})
	}
	sort.SliceStable(remainders, func(i, j int) bool {
		return remainders[i].fraction > remainders[j].fraction
	})
	for units, i := total-allocated, 0; units > 0; units, i = units-1, i+1 {
		allocations[remainders[i%len(remainders)].index]++
	}
	return allocations, true
}

func activeWeightScale(weights []float64, active []bool) (float64, float64) {
	largest := 0.0
	for i, weight := range weights {
		if active[i] {
			largest = math.Max(largest, effectiveWeight(weight))
		}
	}
	sum := 0.0
	for i, weight := range weights {
		if active[i] {
			sum += effectiveWeight(weight) / largest
		}
	}
	return largest, sum
}

func solveStack(n *Node, r Rect, m Metrics, out *[]Placement) bool {
	count := len(n.Children)
	if count == 0 || r.Width < m.MinWidth {
		return false
	}
	if minHeight, ok := stackMinHeight(count, m); !ok || r.Height < minHeight {
		return false
	}
	idx := -1
	for i, child := range n.Children {
		if child.Kind != Leaf {
			return false
		}
		if child.Leaf == n.Expanded {
			idx = i
		}
	}
	if idx < 0 {
		return false
	}
	contentHeight := r.Height - (count-1)*m.TitleHeight
	for i, child := range n.Children {
		if i < idx {
			titleY := r.Y + i*m.TitleHeight
			*out = append(*out, Placement{ID: child.Leaf, TitleBar: Rect{X: r.X, Y: titleY, Width: r.Width, Height: m.TitleHeight}, Collapsed: true, InStack: true})
			continue
		}
		if i == idx {
			*out = append(*out, Placement{
				ID:      child.Leaf,
				Content: Rect{X: r.X, Y: r.Y + idx*m.TitleHeight, Width: r.Width, Height: contentHeight},
				InStack: true,
			})
			continue
		}
		titleY := r.Y + idx*m.TitleHeight + contentHeight + (i-idx-1)*m.TitleHeight
		*out = append(*out, Placement{ID: child.Leaf, TitleBar: Rect{X: r.X, Y: titleY, Width: r.Width, Height: m.TitleHeight}, Collapsed: true, InStack: true})
	}
	return true
}
