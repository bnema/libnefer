package copymode

import (
	"reflect"
	"testing"

	vt "bnema.dev/libnefer/vt"
	"github.com/stretchr/testify/require"
)

// TestModeWithoutADocument calls every exported method of Mode on a nil *Mode
// and on a Mode without a document.
func TestModeWithoutADocument(t *testing.T) {
	paint := func(int, []vt.Cell) { t.Fatal("painted without a document") }
	calls := map[string]func(*Mode){
		"Document":                 func(m *Mode) { require.Nil(t, m.Document()) },
		"Cursor":                   func(m *Mode) { require.Equal(t, Pos{}, m.Cursor()) },
		"Selection":                func(m *Mode) { require.False(t, m.Selection().Enabled) },
		"SetPosition":              func(m *Mode) { require.False(t, m.SetPosition(Pos{})) },
		"Left":                     func(m *Mode) { require.False(t, m.Left()) },
		"Right":                    func(m *Mode) { require.False(t, m.Right()) },
		"Up":                       func(m *Mode) { require.False(t, m.Up()) },
		"Down":                     func(m *Mode) { require.False(t, m.Down()) },
		"WordNext":                 func(m *Mode) { require.False(t, m.WordNext()) },
		"WordBackward":             func(m *Mode) { require.False(t, m.WordBackward()) },
		"WordEnd":                  func(m *Mode) { require.False(t, m.WordEnd()) },
		"MoveRows":                 func(m *Mode) { require.False(t, m.MoveRows(-2)); require.False(t, m.MoveRows(2)) },
		"ScrollRows":               func(m *Mode) { require.False(t, m.ScrollRows(1)) },
		"Page":                     func(m *Mode) { require.False(t, m.Page(1)) },
		"Top":                      func(m *Mode) { require.False(t, m.Top()) },
		"Bottom":                   func(m *Mode) { require.False(t, m.Bottom()) },
		"AtBottom":                 func(m *Mode) { require.Equal(t, m != nil, m.AtBottom()) },
		"ToggleLineSelection":      func(m *Mode) { m.ToggleLineSelection(); require.False(t, m.Selection().Enabled) },
		"StartCharacterSelection":  func(m *Mode) { require.False(t, m.StartCharacterSelection(Pos{})) },
		"ExtendCharacterSelection": func(m *Mode) { m.ToggleLineSelection(); require.False(t, m.ExtendCharacterSelection(Pos{})) },
		"SelectWordAt":             func(m *Mode) { require.False(t, m.SelectWordAt(Pos{})) },
		"ExtendWordSelection":      func(m *Mode) { m.ToggleLineSelection(); require.False(t, m.ExtendWordSelection(Pos{})) },
		"Search":                   func(m *Mode) { require.False(t, m.Search("x")) },
		"SetSearchMatches": func(m *Mode) {
			require.Equal(t, m != nil, m.SetSearchMatches("x", []SearchMatch{{}}, 0))
		},
		"NextSearchMatch": func(m *Mode) { require.False(t, m.NextSearchMatch(1)) },
		"SelectedText":    func(m *Mode) { require.Empty(t, m.SelectedText()) },
		"Render":          func(m *Mode) { require.Zero(t, m.Render().Height) },
		"RenderRows":      func(m *Mode) { m.RenderRows(paint) },
		"RenderRowsRange": func(m *Mode) { m.RenderRowsRange(0, 1, paint) },
	}
	methods := reflect.TypeFor[*Mode]()
	require.Len(t, calls, methods.NumMethod(), "cover every method")
	for i := range methods.NumMethod() {
		name := methods.Method(i).Name
		t.Run(name, func(t *testing.T) {
			call := calls[name]
			require.NotNil(t, call)
			call(nil)
			call(NewMode(nil))
		})
	}
}

// TestCopiedModeKeepsItsMatches covers renderers, which copy a Mode by value.
func TestCopiedModeKeepsItsMatches(t *testing.T) {
	m := modeFor([]string{"aa bb"}, 1)
	require.True(t, m.Search("a"))
	copied := *m
	want := append([]SearchMatch(nil), m.Searches...)
	require.True(t, m.Search("b"))
	require.Equal(t, want, copied.Searches)
}

func TestZeroSnapshotIsAnEmptyDocument(t *testing.T) {
	doc := NewDocument(Snapshot{}, "")
	require.Zero(t, doc.Len())
	require.Zero(t, doc.Width())
	require.Zero(t, doc.Height())
	require.Nil(t, doc.Row(0))
	require.Nil(t, doc.Graphics())
	require.Empty(t, FindMatches(doc, "x"))
	m := NewMode(doc)
	require.False(t, m.Down())
	require.Empty(t, m.SelectedText())
	require.Equal(t, 1, m.Render().Height)
}
