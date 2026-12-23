package layout

import (
	"math"
	"strconv"
	"testing"

	"github.com/stretchr/testify/require"
)

var pixels = Metrics{MinWidth: 200, MinHeight: 80, Gap: 8, TitleHeight: 28}

func splitOf(dir SplitDir, children ...*Node) *Node {
	return &Node{Kind: Split, Dir: dir, Children: children}
}

func stacked(expanded PaneID, ids ...PaneID) *Node {
	n := &Node{Kind: Stack, Expanded: expanded}
	for _, id := range ids {
		n.Children = append(n.Children, NewLeaf(id))
	}
	return n
}

func contentRects(placements []Placement) map[PaneID]Rect {
	out := make(map[PaneID]Rect, len(placements))
	for _, p := range placements {
		out[p.ID] = p.Content
	}
	return out
}

// requireTiled asserts that panes, title bars and dividers cover area exactly,
// without overlapping.
func requireTiled(t *testing.T, area Rect, placements []Placement, dividers []Divider) {
	t.Helper()
	var rects []Rect
	for _, p := range placements {
		for _, r := range []Rect{p.Content, p.TitleBar} {
			if r != (Rect{}) {
				rects = append(rects, r)
			}
		}
	}
	for _, d := range dividers {
		rects = append(rects, d.Rect)
	}
	covered := 0
	for i, r := range rects {
		require.GreaterOrEqual(t, r.X, area.X)
		require.GreaterOrEqual(t, r.Y, area.Y)
		require.LessOrEqual(t, r.X+r.Width, area.X+area.Width)
		require.LessOrEqual(t, r.Y+r.Height, area.Y+area.Height)
		covered += r.Width * r.Height
		for _, other := range rects[i+1:] {
			require.Zero(t, overlap(r.X, r.X+r.Width, other.X, other.X+other.Width)*
				overlap(r.Y, r.Y+r.Height, other.Y, other.Y+other.Height), "%v overlaps %v", r, other)
		}
	}
	require.Equal(t, area.Width*area.Height, covered)
}

func TestSolvePixelMetrics(t *testing.T) {
	t.Parallel()

	noGap := pixels
	noGap.Gap = 0
	area := Rect{X: 10, Y: 20, Width: 808, Height: 608}
	nested := splitOf(Horizontal, NewLeaf("a"), splitOf(Vertical, NewLeaf("b"), NewLeaf("c")))

	tests := []struct {
		name     string
		root     *Node
		metrics  Metrics
		want     map[PaneID]Rect
		titles   map[PaneID]Rect
		dividers []Divider
	}{
		{
			name:     "split",
			root:     splitOf(Horizontal, NewLeaf("a"), NewLeaf("b")),
			metrics:  pixels,
			want:     map[PaneID]Rect{"a": {X: 10, Y: 20, Width: 400, Height: 608}, "b": {X: 418, Y: 20, Width: 400, Height: 608}},
			dividers: []Divider{{Rect: Rect{X: 410, Y: 20, Width: 8, Height: 608}, Dir: Horizontal}},
		},
		{
			name:    "nested split",
			root:    nested,
			metrics: pixels,
			want: map[PaneID]Rect{
				"a": {X: 10, Y: 20, Width: 400, Height: 608},
				"b": {X: 418, Y: 20, Width: 400, Height: 300},
				"c": {X: 418, Y: 328, Width: 400, Height: 300},
			},
			dividers: []Divider{
				{Rect: Rect{X: 410, Y: 20, Width: 8, Height: 608}, Dir: Horizontal},
				{Rect: Rect{X: 418, Y: 320, Width: 400, Height: 8}, Dir: Vertical},
			},
		},
		{
			name:    "stack",
			root:    stacked("b", "a", "b", "c"),
			metrics: pixels,
			want:    map[PaneID]Rect{"a": {}, "b": {X: 10, Y: 48, Width: 808, Height: 552}, "c": {}},
			titles:  map[PaneID]Rect{"a": {X: 10, Y: 20, Width: 808, Height: 28}, "c": {X: 10, Y: 600, Width: 808, Height: 28}},
		},
		{
			name:    "zero gap",
			root:    nested,
			metrics: noGap,
			want: map[PaneID]Rect{
				"a": {X: 10, Y: 20, Width: 404, Height: 608},
				"b": {X: 414, Y: 20, Width: 404, Height: 304},
				"c": {X: 414, Y: 324, Width: 404, Height: 304},
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			placements, dividers, ok := SolveWithDividers(tt.root, area, tt.metrics)
			require.True(t, ok)
			require.Equal(t, tt.want, contentRects(placements))
			for _, p := range placements {
				require.Equal(t, tt.titles[p.ID], p.TitleBar)
			}
			require.Equal(t, tt.dividers, dividers)
			requireTiled(t, area, placements, dividers)
		})
	}
}

func TestSolvePixelMinimums(t *testing.T) {
	t.Parallel()

	row := splitOf(Horizontal, NewLeaf("a"), NewLeaf("b"))
	column := splitOf(Vertical, NewLeaf("a"), NewLeaf("b"))
	stack := stacked("a", "a", "b", "c")

	tests := []struct {
		name string
		root *Node
		area Rect
		want bool
	}{
		{name: "split exact width", root: row, area: Rect{Width: 408, Height: 80}, want: true},
		{name: "split one narrow", root: row, area: Rect{Width: 407, Height: 80}},
		{name: "split exact height", root: column, area: Rect{Width: 200, Height: 168}, want: true},
		{name: "split one short", root: column, area: Rect{Width: 200, Height: 167}},
		{name: "stack exact", root: stack, area: Rect{Width: 200, Height: 136}, want: true},
		{name: "stack one short", root: stack, area: Rect{Width: 200, Height: 135}},
		{name: "stack one narrow", root: stack, area: Rect{Width: 199, Height: 136}},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			placements, dividers, ok := SolveWithDividers(tt.root, tt.area, pixels)
			require.Equal(t, tt.want, ok)
			if tt.want {
				requireTiled(t, tt.area, placements, dividers)
			}
		})
	}
}

func TestPixelOperations(t *testing.T) {
	t.Parallel()

	area := Rect{Width: 1208, Height: 600}

	tests := []struct {
		name  string
		op    func(*testing.T, *Tree)
		focus PaneID
		want  map[PaneID]Rect
	}{
		{
			name: "resize focus",
			op: func(t *testing.T, tr *Tree) {
				require.NoError(t, tr.ResizeFocus(Width, 100, area, pixels))
			},
			focus: "a",
			want:  map[PaneID]Rect{"a": {Width: 700, Height: 600}, "b": {X: 708, Width: 500, Height: 600}},
		},
		{
			name: "focus direction",
			op: func(t *testing.T, tr *Tree) {
				require.NoError(t, tr.FocusDir(Right, area, pixels))
			},
			focus: "b",
			want:  map[PaneID]Rect{"a": {Width: 600, Height: 600}, "b": {X: 608, Width: 600, Height: 600}},
		},
		{
			name: "split into same axis",
			op: func(t *testing.T, tr *Tree) {
				require.NoError(t, tr.Split("b", Right, true, "c", area, pixels))
				require.Len(t, tr.Root.Children, 3)
			},
			focus: "c",
			want: map[PaneID]Rect{
				"a": {Width: 600, Height: 600},
				"b": {X: 608, Width: 296, Height: 600},
				"c": {X: 912, Width: 296, Height: 600},
			},
		},
		{
			name: "consume pane",
			op: func(t *testing.T, tr *Tree) {
				changed, err := tr.ConsumeOrExpelPane("b", Left, area, pixels)
				require.NoError(t, err)
				require.True(t, changed)
			},
			focus: "b",
			want: map[PaneID]Rect{
				"a": {Width: 1208, Height: 296},
				"b": {Y: 304, Width: 1208, Height: 296},
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			tr := &Tree{Root: splitOf(Horizontal, NewLeaf("a"), NewLeaf("b")), Focus: "a"}
			tt.op(t, tr)
			require.Equal(t, tt.focus, tr.Focus)
			placements, ok := Solve(tr.Root, area, pixels)
			require.True(t, ok)
			require.Equal(t, tt.want, contentRects(placements))
		})
	}
}

func TestMetricsUpperBound(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		set  func(*Metrics, int)
	}{
		{name: "min width", set: func(m *Metrics, v int) { m.MinWidth = v }},
		{name: "min height", set: func(m *Metrics, v int) { m.MinHeight = v }},
		{name: "gap", set: func(m *Metrics, v int) { m.Gap = v }},
		{name: "title height", set: func(m *Metrics, v int) { m.TitleHeight = v }},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			m := pixels
			tt.set(&m, 1<<20)
			require.True(t, m.Valid())
			tt.set(&m, 1<<20+1)
			require.False(t, m.Valid())
		})
	}
}

// The minimums of these trees add up to more than a 32-bit int holds.
func TestSolveManyChildrenAtUpperBound(t *testing.T) {
	t.Parallel()

	largest := Metrics{MinWidth: 1 << 20, MinHeight: 1 << 20, Gap: 1 << 20, TitleHeight: 1 << 20}
	ids := make([]PaneID, 4096)
	leaves := make([]*Node, len(ids))
	for i := range ids {
		ids[i] = PaneID(strconv.Itoa(i))
		leaves[i] = NewLeaf(ids[i])
	}
	area := Rect{Width: math.MaxInt32, Height: math.MaxInt32}

	tests := []struct {
		name string
		root *Node
	}{
		{name: "row", root: splitOf(Horizontal, leaves...)},
		{name: "column", root: splitOf(Vertical, leaves...)},
		{name: "stack", root: stacked(ids[0], ids...)},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, ok := Solve(tt.root, area, largest)
			require.False(t, ok)
			tr := &Tree{Root: tt.root, Focus: ids[0]}
			require.ErrorIs(t, tr.Split(ids[1], Right, true, "new", area, largest), ErrTooSmall)
		})
	}
}

func TestSplitSide(t *testing.T) {
	t.Parallel()

	area := Rect{Width: 408, Height: 168}
	left := Rect{Width: 200, Height: 168}
	right := Rect{X: 208, Width: 200, Height: 168}
	top := Rect{Width: 408, Height: 80}
	bottom := Rect{Y: 88, Width: 408, Height: 80}

	tests := []struct {
		name  string
		dir   Direction
		after bool
		want  Rect // of the new pane
	}{
		{name: "left before", dir: Left, want: left},
		{name: "left after", dir: Left, after: true, want: right},
		{name: "right before", dir: Right, want: left},
		{name: "right after", dir: Right, after: true, want: right},
		{name: "up before", dir: Up, want: top},
		{name: "up after", dir: Up, after: true, want: bottom},
		{name: "down before", dir: Down, want: top},
		{name: "down after", dir: Down, after: true, want: bottom},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			tr := NewTree("a")
			require.NoError(t, tr.Split("a", tt.dir, tt.after, "new", area, pixels))
			placements, ok := Solve(tr.Root, area, pixels)
			require.True(t, ok)
			require.Equal(t, tt.want, contentRects(placements)["new"])
		})
	}
}

func TestInvalidMetrics(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name   string
		mutate func(*Metrics)
	}{
		{name: "zero min width", mutate: func(m *Metrics) { m.MinWidth = 0 }},
		{name: "negative min width", mutate: func(m *Metrics) { m.MinWidth = -1 }},
		{name: "zero min height", mutate: func(m *Metrics) { m.MinHeight = 0 }},
		{name: "negative gap", mutate: func(m *Metrics) { m.Gap = -1 }},
		{name: "zero title height", mutate: func(m *Metrics) { m.TitleHeight = 0 }},
	}
	area := Rect{Width: 1000, Height: 1000}
	require.True(t, pixels.Valid())

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			m := pixels
			tt.mutate(&m)
			require.False(t, m.Valid())

			tr := &Tree{Root: splitOf(Horizontal, NewLeaf("a"), stacked("b", "b", "c")), Focus: "b"}
			before := tr.Clone()
			_, ok := Solve(tr.Root, area, m)
			require.False(t, ok)
			_, _, ok = SolveWithDividers(tr.Root, area, m)
			require.False(t, ok)

			require.ErrorIs(t, tr.Split("a", Right, true, "d", area, m), ErrTooSmall)
			require.ErrorIs(t, tr.StackNew("a", "d", area, m), ErrTooSmall)
			require.ErrorIs(t, tr.ToggleStack("b", area, m), ErrTooSmall)
			require.ErrorIs(t, tr.ResizeFocus(Width, 1, area, m), ErrTooSmall)
			require.ErrorIs(t, tr.Equalize(area, m), ErrTooSmall)
			_, err := tr.FocusSpan(area, m)
			require.ErrorIs(t, err, ErrTooSmall)
			_, err = tr.EntryPane(Left, Rect{}, area, m)
			require.ErrorIs(t, err, ErrTooSmall)
			require.ErrorIs(t, tr.FocusEnter(Left, Rect{}, area, m), ErrTooSmall)
			require.ErrorIs(t, tr.FocusDir(Down, area, m), ErrTooSmall, "stack-local move")
			_, err = tr.ConsumeOrExpelPane("a", Right, area, m)
			require.ErrorIs(t, err, ErrTooSmall)
			_, err = tr.ConsumeOrExpelPane("a", Left, area, m)
			require.ErrorIs(t, err, ErrTooSmall, "edge no-op")

			require.ErrorIs(t, tr.Split("missing", Right, true, "d", area, m), ErrNotFound)
			require.ErrorIs(t, tr.StackNew("missing", "d", area, m), ErrNotFound)
			require.ErrorIs(t, tr.ToggleStack("missing", area, m), ErrNotFound)
			require.ErrorIs(t, tr.ResizeFocus(Height, 1, area, m), ErrNotInSplit)
			_, err = tr.ConsumeOrExpelPane("a", Up, area, m)
			require.ErrorIs(t, err, ErrInvalidDirection)
			_, err = tr.ConsumeOrExpelPane("missing", Left, area, m)
			require.ErrorIs(t, err, ErrNotFound)

			require.Equal(t, before, tr, "failed operations must not change the tree")
		})
	}
}
