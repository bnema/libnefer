package store

import (
	"context"
	"errors"
	"path/filepath"
	"testing"

	"bnema.dev/libnefer/mux/snapshot"

	vt "bnema.dev/libnefer/vt"
	renderer "bnema.dev/libnefer/vt/ansi"
)

// collectAll runs one GC pass the way a caller with records does: every
// listed incarnation absent from keep is an orphan.
func collectAll(ctx context.Context, r *Repository, keep map[snapshot.IncarnationID]snapshot.CheckpointRef) error {
	ids, err := r.SnapshotIncarnations(ctx)
	if err != nil {
		return err
	}
	var collected error
	for _, id := range ids {
		var ref *snapshot.CheckpointRef
		if committed, ok := keep[id]; ok {
			ref = &committed
		}
		collected = errors.Join(collected, r.CollectIncarnationGarbage(ctx, id, ref))
	}
	return collected
}

func newRepository(t testing.TB, dir string) *Repository {
	t.Helper()
	repo, err := New(dir, nil)
	if err != nil {
		t.Fatal(err)
	}
	return repo
}

func privateDir(t *testing.T) string {
	t.Helper()
	return filepath.Join(t.TempDir(), "private")
}

func canonicalHistoryBlob(t testing.TB, lines ...string) []byte {
	t.Helper()
	history := vt.NewHistory(vt.HistoryConfig{MaxRows: len(lines), ChunkRows: len(lines)})
	for _, text := range lines {
		if text == "" {
			continue
		}
		row := make([]renderer.Cell, 0, len(text))
		for _, r := range text {
			row = append(row, renderer.Cell{Rune: r})
		}
		if err := history.Append(row, vt.LineBound{End: len(row)}); err != nil {
			t.Fatal(err)
		}
	}
	blob, err := vt.MarshalHistory(history.SealAndView())
	if err != nil {
		t.Fatal(err)
	}
	return blob
}
