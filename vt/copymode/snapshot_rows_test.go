package copymode

import (
	"math"

	vt "bnema.dev/libnefer/vt"
	renderer "bnema.dev/libnefer/vt/ansi"
)

// newSnapshotFromLines builds a snapshot from raw rows and their bounds.
func newSnapshotFromLines(rows [][]renderer.Cell, bounds []vt.LineBound, width, height int) Snapshot {
	history := vt.NewHistory(vt.HistoryConfig{
		MaxRows:   max(len(rows), 1),
		MaxBytes:  math.MaxUint64, // Input is already owned and bounded by the caller.
		ChunkRows: 256,
	})
	for i, row := range rows {
		bound := vt.LineBound{End: len(row)}
		if i < len(bounds) {
			bound = bounds[i]
		}
		if err := history.Append(row, bound); err != nil {
			panic("copy snapshot: configured history rejected supplied row")
		}
	}
	return Snapshot{history: history.SealAndView(), Width: width, Height: height}
}

// newSnapshotFromRows builds a snapshot whose rows are all hard logical lines.
func newSnapshotFromRows(rows [][]renderer.Cell, width, height int) Snapshot {
	return newSnapshotFromLines(rows, nil, width, height)
}
