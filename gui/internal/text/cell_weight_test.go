package text

import (
	"maps"
	"os"
	"path/filepath"
	"testing"

	"github.com/go-text/typesetting/font"
	"github.com/stretchr/testify/require"
)

func TestCellFontWeights(t *testing.T) {
	catalog, err := Load(DirectorySource(fixtureDir))
	require.NoError(t, err)
	e := NewEngine(catalog)
	ink := func(g CellGlyph) (sum int) {
		key, err := GlyphKey(g.Face, g.ID, 40, 0, g.Face.Variations)
		require.NoError(t, err)
		mask, err := Rasterize(g.Face, key)
		require.NoError(t, err)
		for _, a := range mask.Alpha.Pix {
			sum += int(a)
		}
		return sum
	}
	variable := []string{"Adwaita Sans"}
	last := 0
	for _, weight := range []float32{100, 400, 700, 900} {
		got := ink(e.CellFont(variable, weight, 700).Glyph('H', false, false))
		require.Greater(t, got, last, "weight %v", weight)
		require.Equal(t, got, ink(e.CellFont(variable, 400, weight).Glyph('H', true, false)), "bold weight %v", weight)
		last = got
	}
	f := e.CellFont(variable, 300, 700)
	require.Same(t, f, e.CellFont(variable, 300, 700))
	require.Same(t, f.Glyph('H', false, false).Face, f.Glyph('x', false, false).Face)
	static := e.CellFont([]string{"Noto Sans"}, 300, 700)
	require.Same(t, static.Glyph('H', false, false).Face, static.Glyph('H', true, false).Face)
	for i := range 100 {
		e.CellFont(variable, float32(100+i), 700)
	}
	require.LessOrEqual(t, len(e.cells), maxCellFonts)
	e.Reset()
	require.Empty(t, e.cells)
}

// Static families pick the nearest installed weight.
func TestCellFontNearestWeight(t *testing.T) {
	data, err := os.ReadFile(filepath.Join(fixtureDir, "NotoSans-Regular.ttf"))
	require.NoError(t, err)
	s := &countingSource{data: map[string][]byte{}, reads: map[string]int{}}
	for path, weight := range map[string]font.Weight{"300": 300, "500": 500, "800": 800} {
		s.data[path] = data
		s.entries = append(s.entries, FontFile{Path: path, Family: "Some Mono", Aspect: font.Aspect{Weight: weight, Stretch: 1}})
	}
	c, err := Load(s)
	require.NoError(t, err)
	e := NewEngine(c)
	for weight, want := range map[float32]font.Weight{100: 300, 400: 500, 600: 800, 900: 800} {
		require.Equal(t, want, e.CellFont([]string{"Some Mono"}, weight, 700).Glyph('x', false, false).Face.Aspect.Weight, "weight %v", weight)
	}
}

// Fonts tried one after the other do not stay loaded.
func TestResetReleasesFaces(t *testing.T) {
	data, err := os.ReadFile(filepath.Join(fixtureDir, "NotoSans-Regular.ttf"))
	require.NoError(t, err)
	s := &countingSource{data: map[string][]byte{}, reads: map[string]int{}}
	families := []string{"One", "Two", "Three", "Four", "Five"}
	for _, family := range families {
		s.data[family] = data
		s.entries = append(s.entries, FontFile{Path: family, Family: family, Aspect: font.Aspect{Weight: 400, Stretch: 1}})
	}
	c, err := Load(s)
	require.NoError(t, err)
	e := NewEngine(c)
	for range 3 {
		for _, family := range families {
			e.Reset()
			l, err := e.Measure("Hello", Request{Families: []string{family}, Size: 16}, 0)
			require.NoError(t, err)
			require.Equal(t, family, l.Lines[0].Runs[0].Face.Family)
			loaded := 0
			for _, f := range c.Faces {
				if f.Shape != nil {
					loaded++
				}
			}
			require.LessOrEqual(t, loaded, 2, "after %s", family)
		}
	}
	require.True(t, e.HasFamily("three"))
	require.False(t, e.HasFamily("Six"))
	require.False(t, e.HasFamily(" "))
	require.Len(t, s.reads, len(families))
}

// Files of the fonts in use are read once, however often the styles change.
func TestResetKeepsFacesInUse(t *testing.T) {
	data, err := os.ReadFile(filepath.Join(fixtureDir, "AdwaitaSans-Regular.ttf"))
	require.NoError(t, err)
	s := &countingSource{data: map[string][]byte{"text": data, "cells": data}, reads: map[string]int{}}
	for _, path := range []string{"text", "cells"} {
		s.entries = append(s.entries, FontFile{Path: path, Family: path, Aspect: font.Aspect{Weight: 400, Stretch: 1}})
	}
	c, err := Load(s)
	require.NoError(t, err)
	e := NewEngine(c)
	var first map[string]int
	for i := range 4 {
		_, err := e.Measure("Hello", Request{Families: []string{"text"}, Size: 16 + float64(i)}, 0)
		require.NoError(t, err)
		require.NotNil(t, e.CellFont([]string{"cells"}, 400, 700).Glyph('x', false, false).Face)
		e.Reset()
		if i == 0 {
			first = maps.Clone(s.reads)
		}
	}
	require.Equal(t, first, s.reads)
}
