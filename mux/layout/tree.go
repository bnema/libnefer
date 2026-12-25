// Package layout arranges panes in a tree of splits and stacks, and computes
// where each pane goes in an area. It knows nothing about what a pane shows.
package layout

// Rect is an axis-aligned rectangle, in the unit the caller lays out with.
type Rect struct {
	X, Y, Width, Height int
}

// PaneID is an opaque pane identifier owned by higher layers.
type PaneID string

// Kind identifies the topology role of a Node.
type Kind int

const (
	Leaf Kind = iota
	Split
	Stack
)

// Direction is used for split and focus operations.
type Direction int

const (
	Left Direction = iota
	Right
	Up
	Down
)

// SplitDir is the axis used by a split container.
type SplitDir int

const (
	Horizontal SplitDir = iota // children are laid out left-to-right
	Vertical                   // children are laid out top-to-bottom
)

// Metrics are the sizes a layout is solved with, in the same unit as the area:
// cells for a terminal client, pixels for a graphical one.
type Metrics struct {
	MinWidth, MinHeight int // smallest pane, > 0
	Gap                 int // between split siblings, >= 0
	TitleHeight         int // collapsed stack member, > 0
}

// maxSize bounds every Metrics size, so that the sizes of any tree that fits in
// memory add up within a 64-bit int.
const maxSize = 1 << 20

// Valid reports whether every size is within its allowed range: at least the
// minimum noted on its field, and at most 1<<20.
func (m Metrics) Valid() bool {
	return m.MinWidth > 0 && m.MinWidth <= maxSize &&
		m.MinHeight > 0 && m.MinHeight <= maxSize &&
		m.Gap >= 0 && m.Gap <= maxSize &&
		m.TitleHeight > 0 && m.TitleHeight <= maxSize
}

// Axis identifies the dimension changed by a resize operation.
type Axis int

const (
	Width Axis = iota
	Height
)

// Node is a recursive pane layout node. Leaf is meaningful for Leaf nodes; Dir
// and Children are meaningful for Split nodes; Children and Expanded are
// meaningful for Stack nodes.
type Node struct {
	Kind     Kind
	Dir      SplitDir
	Children []*Node
	Leaf     PaneID
	Expanded PaneID
	Weight   float64
}

// Tree is a pane layout plus its focused pane. A method that fails leaves the
// tree unchanged.
type Tree struct {
	Root  *Node
	Focus PaneID
}

// Placement is the solved geometry for a pane.
type Placement struct {
	ID        PaneID
	Content   Rect
	TitleBar  Rect
	Collapsed bool
	InStack   bool
}

func NewLeaf(id PaneID) *Node { return &Node{Kind: Leaf, Leaf: id} }

func NewTree(id PaneID) *Tree { return &Tree{Root: NewLeaf(id), Focus: id} }

func axisFor(dir Direction) SplitDir {
	if dir == Left || dir == Right {
		return Horizontal
	}
	return Vertical
}

func (n *Node) clone() *Node {
	if n == nil {
		return nil
	}
	out := *n
	if len(n.Children) > 0 {
		out.Children = make([]*Node, len(n.Children))
		for i, child := range n.Children {
			out.Children[i] = child.clone()
		}
	}
	return &out
}

func (t *Tree) clone() *Tree {
	if t == nil {
		return nil
	}
	return &Tree{Root: t.Root.clone(), Focus: t.Focus}
}

// Clone returns an independent copy of the tree.
func (t *Tree) Clone() *Tree { return t.clone() }
