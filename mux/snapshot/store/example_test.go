package store_test

import (
	"context"
	"crypto/rand"
	"fmt"
	"log"
	"os"
	"strings"

	"bnema.dev/libnefer/mux/layout"
	"bnema.dev/libnefer/mux/snapshot"
	"bnema.dev/libnefer/mux/snapshot/store"
	"bnema.dev/libnefer/vt"
)

// Save one pane as generation 1 of a new incarnation, then restore it.
func Example() {
	if err := saveAndRestore(context.Background()); err != nil {
		log.Fatal(err)
	}
	// Output:
	// one
	// two
	// three
	// $ make
}

func saveAndRestore(ctx context.Context) error {
	history := vt.HistoryConfig{MaxRows: 100, ChunkRows: 2}
	screen := vt.NewScreenWithHistory(20, 2, history)
	screen.Write([]byte("one\r\ntwo\r\nthree\r\n$ make"))

	id, err := snapshot.NewIncarnationID(rand.Reader)
	if err != nil {
		return err
	}
	// Build: capture where the terminal runs, encode anywhere.
	captured := snapshot.CapturePane(screen)
	var encoder snapshot.Encoder // one per incarnation
	build := encoder.Begin(id)
	pane := snapshot.ManifestPane{ID: "shell"}
	if err := build.Pane(&pane, captured); err != nil {
		return err
	}
	m := snapshot.Manifest{
		Generation: 1, IncarnationID: id, Name: "work",
		Tabs: []snapshot.ManifestTab{{
			Cols: 20, Rows: 2, Focus: "shell", Tree: layout.NewTree("shell"),
			Panes: []snapshot.ManifestPane{pane},
		}},
	}
	manifest, err := snapshot.MarshalManifest(m)
	if err != nil {
		return err
	}

	// Publish, then record the reference.
	dir, err := os.MkdirTemp("", "snapshots")
	if err != nil {
		return err
	}
	defer os.RemoveAll(dir)
	repo, err := store.New(dir, nil)
	if err != nil {
		return err
	}
	if err := repo.Publish(ctx, snapshot.Publication{
		IncarnationID: id, Name: "work", Generation: 1, Manifest: manifest, Objects: build.Objects(m),
	}); err != nil {
		return err
	}
	record := snapshot.CheckpointRef{Generation: 1, ManifestDigest: snapshot.ManifestDigest(manifest)}
	build.Commit(m) // once the record is saved

	// Load the recorded checkpoint and read the pane back.
	generation, err := repo.LoadCheckpoint(ctx, id, "work", record)
	if err != nil {
		return err
	}
	loaded, err := snapshot.OpenManifest(generation)
	if err != nil {
		return err
	}
	budget := snapshot.MaxGenerationPayloadBytes // for all the panes
	saved, err := generation.History(loaded.Tabs[0].Panes[0], &budget)
	if err != nil {
		return err
	}
	restored, err := vt.NewScreenWithRecoveryTranscript(20, 2, history, saved.Sealed, saved.Tail, saved.Transcript)
	if err != nil {
		return err
	}
	rows := restored.History().View()
	for y := range rows.Len() {
		var line strings.Builder
		for _, cell := range rows.Row(y) {
			line.WriteRune(cell.Rune)
		}
		fmt.Println(strings.TrimRight(line.String(), " "))
	}
	return nil
}
