package layout_test

import (
	"fmt"

	"bnema.dev/libnefer/mux/layout"
)

func Example() {
	pixels := layout.Metrics{MinWidth: 200, MinHeight: 80, Gap: 8, TitleHeight: 28}
	area := layout.Rect{Width: 1288, Height: 720}

	tree := layout.NewTree("editor")
	if err := tree.Split("editor", layout.Right, true, "shell", area, pixels); err != nil {
		fmt.Println(err)
		return
	}
	placements, ok := layout.Solve(tree.Root, area, pixels)
	if !ok {
		return
	}
	for _, p := range placements {
		fmt.Println(p.ID, p.Content.X, p.Content.Width, p.Content.Height)
	}
	// Output:
	// editor 0 640 720
	// shell 648 640 720
}
