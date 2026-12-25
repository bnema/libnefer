package layout

import (
	"fmt"
	"testing"

	"bnema.dev/libnefer/gui/internal/css"
)

// As in CSS, a percentage of a height that depends on the content is auto, and
// no constraint for min-height and max-height.
func TestPercentHeightInAutoParent(t *testing.T) {
	parents := map[string]struct {
		kind  Kind
		style string
	}{
		"block":              {Box, "display:block"},
		"block min-height":   {Box, "display:block; min-height:80px"},
		"stack":              {Stack, "display:block"},
		"scroll":             {Scroll, "display:block"},
		"column":             {Box, "display:flex; flex-direction:column"},
		"column min-height":  {Box, "display:flex; flex-direction:column; min-height:80px"},
		"row":                {Box, "display:flex; align-items:flex-start"},
		"row, wrapped lines": {Box, "display:flex; align-items:flex-start; flex-wrap:wrap"},
	}
	for name, p := range parents {
		for _, style := range []string{
			"height:100%", "height:50%", "height:150%", "min-height:150%", "max-height:100%", "max-height:50%",
			"height:50%; min-height:150%; max-height:10%",
		} {
			t.Run(name+"/"+style, func(t *testing.T) {
				e := css.Compile(css.UA(), css.Parse(fmt.Sprintf("app{display:block} parent{%s} child{display:block; %s} leaf{display:block; height:20px}", p.style, style)))
				app := e.Compute(&css.Element{Type: "app"}, nil)
				parent := e.Compute(&css.Element{Type: "parent"}, app)
				child := e.Compute(&css.Element{Type: "child"}, parent)
				leaf := e.Compute(&css.Element{Type: "leaf"}, child)
				root := node("app", Box, *app.Style,
					node("parent", p.kind, *parent.Style,
						node("child", Box, *child.Style, node("leaf", Box, *leaf.Style))))
				out, err := Layout(root, Options{Width: 200, Height: 300})
				if err != nil {
					t.Fatal(err)
				}
				if got := out.Tree.Children[0].Children[0].Border.H; got != 20 {
					t.Errorf("child height %g, want its content height 20", got)
				}
			})
		}
	}
}

// layoutPercent lays out app > parent > child > leaf in a window of 200 by 300
// and returns the heights of parent and child. The leaf is 20 high.
func layoutPercent(t *testing.T, app, parent, child string, edit func(app, parent *Node)) (parentH, childH float64) {
	t.Helper()
	e := css.Compile(css.UA(), css.Parse(fmt.Sprintf("app{%s} parent{display:block; %s} child{display:block; %s} leaf{display:block; height:20px}", app, parent, child)))
	a := e.Compute(&css.Element{Type: "app"}, nil)
	p := e.Compute(&css.Element{Type: "parent"}, a)
	c := e.Compute(&css.Element{Type: "child"}, p)
	l := e.Compute(&css.Element{Type: "leaf"}, c)
	pn := node("parent", Box, *p.Style, node("child", Box, *c.Style, node("leaf", Box, *l.Style)))
	root := node("app", Box, *a.Style, pn)
	if edit != nil {
		edit(root, pn)
	}
	out, err := Layout(root, Options{Width: 200, Height: 300})
	if err != nil {
		t.Fatal(err)
	}
	pr, _ := find(out.Tree, "parent")
	cr, _ := find(out.Tree, "child")
	return pr.H, cr.H
}

func TestPercentHeightInFlexAndLayer(t *testing.T) {
	const column = "display:flex; flex-direction:column"
	anchored := func(app, parent *Node) {
		parent.HasAnchor, parent.Anchor = true, Anchor{Point: true, Side: SideBelow}
		app.Children = []*Node{{ID: "layer", Kind: Layer, Children: []*Node{parent}}}
	}
	for name, tc := range map[string]struct {
		app, parent, child string
		edit               func(app, parent *Node)
		parentH, childH    float64
	}{
		"percent flex-basis is auto":     {app: column, parent: "flex-basis:50%; height:100px", child: "height:50%", parentH: 100, childH: 50},
		"inflexible basis is definite":   {app: column, parent: "flex:0 0 100px", child: "height:50%", parentH: 100, childH: 50},
		"growing basis is not":           {app: column, parent: "flex:1 0 100px", child: "height:50%", parentH: 100, childH: 20},
		"fixed height is definite":       {app: column, child: "height:50%", edit: func(_, p *Node) { p.HasFixedH, p.FixedH = true, 100 }, parentH: 100, childH: 50},
		"percent min-height allows less": {app: column + "; max-height:10px", parent: "min-height:50%", parentH: 10, childH: 20},
		"anchored, height of content":    {child: "height:50%", edit: anchored, parentH: 20, childH: 20},
		"anchored, set height":           {parent: "height:100px", child: "height:50%", edit: anchored, parentH: 100, childH: 50},
	} {
		t.Run(name, func(t *testing.T) {
			parentH, childH := layoutPercent(t, tc.app, tc.parent, tc.child, tc.edit)
			if parentH != tc.parentH || childH != tc.childH {
				t.Errorf("heights %g and %g, want %g and %g", parentH, childH, tc.parentH, tc.childH)
			}
		})
	}
}

func TestPercentHeightInDefiniteParent(t *testing.T) {
	for name, style := range map[string]string{
		"pixels":         "height:200px",
		"percentage":     "height:100%",
		"flex item":      "flex-grow:1",
		"stretched item": "",
	} {
		t.Run(name, func(t *testing.T) {
			root := "display:flex; flex-direction:column; height:200px"
			if name == "stretched item" {
				root = "display:flex; height:200px"
			}
			e := css.Compile(css.UA(), css.Parse(fmt.Sprintf("app{%s} parent{display:block; %s} child{display:block; height:50%%}", root, style)))
			app := e.Compute(&css.Element{Type: "app"}, nil)
			parent := e.Compute(&css.Element{Type: "parent"}, app)
			child := e.Compute(&css.Element{Type: "child"}, parent)
			out, err := Layout(node("app", Box, *app.Style, node("parent", Box, *parent.Style, node("child", Box, *child.Style))), Options{Width: 200, Height: 300})
			if err != nil {
				t.Fatal(err)
			}
			if got := out.Tree.Children[0].Children[0].Border.H; got != 100 {
				t.Errorf("child height %g, want 100", got)
			}
		})
	}
}
