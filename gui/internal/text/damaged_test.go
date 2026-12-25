package text

import (
	"encoding/binary"
	"os"
	"path/filepath"
	"testing"

	"github.com/go-text/typesetting/font"
	"github.com/stretchr/testify/require"
)

// A damaged font never ends the program: text falls back to another one, or
// loses the glyphs that cannot be drawn.
func TestDamagedFonts(t *testing.T) {
	const static, variable = "NotoSans-Regular.ttf", "AdwaitaSans-Regular.ttf"
	good, err := os.ReadFile(filepath.Join(fixtureDir, static))
	require.NoError(t, err)
	for _, tt := range []struct {
		name, file, table string
		at                int // in the table
		value             byte
	}{
		{"glyph offsets", static, "loca", 2570, 127},
		{"glyph offsets of a variable font", variable, "loca", 709, 127},
		{"kerning", variable, "GPOS", 59, 1},
		{"kerning of a static font", static, "GPOS", 57, 0},
		{"character map", static, "cmap", 979, 127},
		{"character map of a variable font", variable, "cmap", 1993, 1},
		{"substitutions", variable, "GSUB", 116, 1},
		{"substitutions of a static font", static, "GSUB", 1981, 127},
		{"glyph variations", variable, "glyf", 221, 1},
		{"width variations", variable, "HVAR", 69, 0},
	} {
		t.Run(tt.name, func(t *testing.T) {
			data, err := os.ReadFile(filepath.Join(fixtureDir, tt.file))
			require.NoError(t, err)
			sfntTable(t, data, tt.table)[tt.at] = tt.value
			dir := t.TempDir()
			paths := map[string][]byte{"damaged.ttf": data, "good.ttf": good}
			c := &Catalog{source: SystemSource{}}
			for name, family := range map[string]string{"damaged.ttf": "Damaged", "good.ttf": "Noto Sans"} {
				path := filepath.Join(dir, name)
				require.NoError(t, os.WriteFile(path, paths[name], 0o600))
				c.Faces = append(c.Faces, c.newFace(FontFile{Path: path, Family: family, Aspect: font.Aspect{Weight: 400, Stretch: 1}}))
			}
			damaged := c.match("damaged", Request{})
			require.NotNil(t, damaged)
			e := NewEngine(c)
			families := []string{"Damaged"}
			draw := func(f *Face, id font.GID) {
				for _, hint := range []bool{false, true} {
					key, err := GlyphKey(f, id, 20, 0, f.Variations)
					require.NoError(t, err)
					key.Hint = hint
					_, _ = Rasterize(f, key) // a glyph may be lost
				}
			}
			cells := e.CellFont(families, 700, 900)
			for r := rune(' '); r < 0x180; r++ {
				if g := cells.Glyph(r, r%2 == 0, false); g.Face != nil {
					draw(g.Face, g.ID)
				}
			}
			m := cells.Metrics(20)
			require.Positive(t, m.Width)
			for _, s := range []string{"office AVAT", "\u00e9\u0301 fi", ""} {
				l, err := e.Measure(s, Request{Families: families, Size: 20, Weight: 700}, 0)
				require.NoError(t, err)
				require.Positive(t, l.LineHeight)
				for _, line := range l.Lines {
					require.Positive(t, line.Width)
					for _, run := range line.Runs {
						for _, g := range run.Glyphs {
							draw(run.Face, g.ID)
						}
					}
				}
			}
			require.True(t, damaged.bad)
			require.NotEmpty(t, c.Diagnostics)
		})
	}
}

// Axis maps that do not match the axes leave the default instance.
func TestDamagedAxisMaps(t *testing.T) {
	data, err := os.ReadFile(filepath.Join(fixtureDir, "AdwaitaSans-Regular.ttf"))
	require.NoError(t, err)
	fvar := sfntTable(t, data, "fvar")
	// Keep one axis, as the weight, while avar maps two.
	binary.BigEndian.PutUint16(fvar[8:], 1)
	binary.BigEndian.PutUint16(fvar[12:], 0)
	copy(fvar[16:], "wght")
	c, err := Load(MemorySource{"a.ttf": data})
	require.NoError(t, err)
	require.NotZero(t, c.Faces[0].weights)
	l, err := NewEngine(c).Measure("Hello", Request{Families: []string{"Adwaita Sans"}, Size: 20, Weight: 700}, 0)
	require.NoError(t, err)
	require.Positive(t, l.Width)
	require.Same(t, c.Faces[0].Shape, l.Lines[0].Runs[0].Face.Shape)
}

// A damaged character map read ahead of the font leaves the answer to the full
// load.
func TestDamagedCharacterMapAhead(t *testing.T) {
	data, err := os.ReadFile(filepath.Join(fixtureDir, "NotoSans-Regular.ttf"))
	require.NoError(t, err)
	sfntTable(t, data, "cmap")[979] = 127
	s := &countingSource{data: map[string][]byte{"a": data}, reads: map[string]int{}, entries: []FontFile{{Path: "a", Family: "A"}}}
	c, err := Load(s)
	require.NoError(t, err)
	require.False(t, c.Faces[0].cmapLacks([]rune("a")))
	require.Equal(t, 1, s.reads["a"])
}
