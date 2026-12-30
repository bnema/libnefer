package ui

import (
	"fmt"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"bnema.dev/libnefer/gui/internal/css"
	"bnema.dev/libnefer/gui/internal/layout"
)

// prose is a list of blocks of text of different heights, each after a row that
// is the space above it.
type prose struct {
	r      *runtime
	drag   TextDrag
	texts  []string
	blocks []Block
	built  int
	row    float64
}

func (p *prose) RowText(row int) string { return p.texts[row] }

func newProse(t *testing.T, count int) *prose {
	p := &prose{r: textHitRuntime(t), row: 8}
	p.r.width, p.r.height = 400, 600
	for i := range count {
		p.texts = append(p.texts, fmt.Sprintf("block %d words", i))
		p.blocks = append(p.blocks, Block{After: i, Key: fmt.Sprint(i), Estimate: 40, Text: true})
	}
	p.settle()
	return p
}

func (p *prose) view(f *Frame) {
	rows := f.Root().VirtualList(len(p.texts), p.row, nil, Key("vl"), Inline("height:200px"), Blocks(p.blocks))
	p.drag.Track(rows, p)
	p.built = 0
	after := func(i int) {
		for _, b := range rows.BlocksAfter(i) {
			node, ok := rows.Block(b.Key)
			if ok {
				p.built++
				// Every third block is taller.
				node.Text(p.texts[b.After], TextOffset(0), Inline(fmt.Sprintf("height:%dpx", 20+30*(b.After%3/2))))
			}
		}
	}
	after(rows.First() - 1)
	for i := rows.First(); i < rows.Last(); i++ {
		rows.Row(i)
		after(i)
	}
}

func (p *prose) build() { p.r.Redraw(); p.r.Build(p.view) }

func (p *prose) settle() {
	for range 4 {
		p.build()
	}
}

// start is the left middle of block key.
func (p *prose) start(t *testing.T, key string) (x, y float64) {
	t.Helper()
	for _, e := range p.r.committed.children[0].children[0].children {
		if e.typ == "vlblock" && e.key == key {
			n := resultByID(p.r.output.Tree, idKey(e.identity))
			require.NotNil(t, n)
			return n.Border.X + 1, n.Border.Y + 10
		}
	}
	t.Fatalf("block %s is not built", key)
	return 0, 0
}

func (p *prose) pointer(kind string, x, y float64) {
	in := platformInput{Kind: kind, X: x, Y: y}
	if kind != "motion" {
		in.Button = pointerPrimary
	}
	p.r.route(in)
	p.build()
}

func (p *prose) selected() string {
	from, to := p.drag.Range()
	if from.Row == to.Row {
		return p.texts[from.Row][from.Offset:to.Offset]
	}
	parts := []string{p.texts[from.Row][from.Offset:]}
	parts = append(parts, p.texts[from.Row+1:to.Row]...)
	return strings.Join(append(parts, p.texts[to.Row][:to.Offset]), "\n")
}

func TestTextBlocksAreVirtual(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		few, many := newProse(t, 100), newProse(t, 10_000)
		assert.Equal(t, few.built, many.built)
		assert.Less(t, many.built, 20)
	})
}

// The rows only number the blocks: they can be far thinner than a pixel, and
// the last block still shows whole at the end.
func TestThinRowsReachTheLastBlock(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		for _, row := range []float64{8, 1, 0.01} {
			p := newProse(t, 2000)
			p.row = row
			p.settle()
			p.r.route(platformInput{Kind: "motion", X: 20, Y: 20})
			for range 3 {
				p.r.route(platformInput{Kind: "axis", X: 20, Y: 20, DY: 1e7})
				p.settle()
			}
			list := p.r.committed.children[0]
			view := resultByID(p.r.output.Tree, idKey(list.identity)).Content
			var last *element
			for _, e := range list.children[0].children {
				if e.typ == "vlblock" && e.key == "1999" {
					last = e
				}
			}
			require.NotNil(t, last, "row %g", row)
			n := resultByID(p.r.output.Tree, idKey(last.identity))
			assert.InDelta(t, view.Y+view.H, n.Border.Y+n.Border.H, 1.5, "row %g", row)
		}
	})
}

// The heights are estimates until measured: End still ends on the last block.
func TestEndReachesTheLastOfUnmeasuredBlocks(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		p := newProse(t, 2000)
		for i := range p.blocks {
			p.blocks[i].Estimate = 5 // far too little
		}
		p.row = 0.01
		p.settle()
		x, y := p.start(t, "0")
		p.pointer("motion", x, y)
		p.pointer("press", x, y)
		p.pointer("release", x, y)
		p.r.route(key("end"))
		for range 200 {
			time.Sleep(16 * time.Millisecond)
			p.build()
		}
		list := p.r.committed.children[0]
		view := resultByID(p.r.output.Tree, idKey(list.identity)).Content
		var last *element
		for _, e := range list.children[0].children {
			if e.typ == "vlblock" && e.key == "1999" {
				last = e
			}
		}
		require.NotNil(t, last)
		n := resultByID(p.r.output.Tree, idKey(last.identity))
		assert.InDelta(t, view.Y+view.H, n.Border.Y+n.Border.H, 1.5)
	})
}

func TestTrackSelectsAcrossTextBlocks(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		p := newProse(t, 20)
		x, y := p.start(t, "0")
		p.pointer("motion", x, y)
		p.pointer("press", x, y)
		assert.True(t, p.drag.Active())
		x2, y2 := p.start(t, "2")
		p.pointer("motion", x2+300, y2)
		p.pointer("release", x2+300, y2)
		p.settle()
		assert.False(t, p.drag.Active())
		assert.Equal(t, "block 0 words\nblock 1 words\nblock 2 words", p.selected())
		assert.Same(t, p.r.committed.children[0].identity, p.r.state.focus, "a press on a block focuses the list")
	})
}

func TestTrackSelectsAWordOnADoubleClick(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		p := newProse(t, 5)
		x, y := p.start(t, "1")
		p.pointer("motion", x, y)
		for range 2 {
			p.pointer("press", x, y)
			p.pointer("release", x, y)
		}
		assert.Equal(t, "block", p.selected())
	})
}

func TestSpanBackgroundIsPaintedBehindItsRange(t *testing.T) {
	r := spanRuntime(t)
	r.styles = css.Compile(css.UA(), css.Parse(`text { font-size: 16px; } span.selected { background-color: #00ff00; }`))
	r.Build(func(f *Frame) { f.Root().Spans("one two three", []Span{{4, 7, "selected"}}) })
	var fills []layout.Command
	text := -1
	for i, cmd := range r.output.Display {
		switch cmd.Op {
		case "rect":
			fills = append(fills, cmd)
			assert.Equal(t, -1, text, "a fill is under the text")
		case "text":
			text = i
		}
	}
	require.Len(t, fills, 1)
	n := r.output.Tree.Children[0]
	left, _ := layout.CharSpan(n, "one two three", css.KeywordStart, 4)
	right, _ := layout.CharSpan(n, "one two three", css.KeywordStart, 7)
	assert.InDelta(t, left, fills[0].Rect.X, 0.5)
	assert.InDelta(t, right-left, fills[0].Rect.W, 0.5)
	assert.Equal(t, n.Lines[0].Height, fills[0].Rect.H)
}
