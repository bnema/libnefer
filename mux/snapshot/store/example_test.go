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

	// Build: one object per sealed chunk, one for the tail and one for the
	// visible screen.
	var objects []snapshot.Object
	object := func(kind snapshot.ObjectKind, payload []byte, err error) (snapshot.ObjectRef, error) {
		if err != nil {
			return snapshot.ObjectRef{}, err
		}
		o, err := snapshot.MarshalObject(kind, payload)
		if err != nil {
			return snapshot.ObjectRef{}, err
		}
		objects = append(objects, o)
		return snapshot.ObjectRef{Kind: kind, Digest: o.Digest, Size: uint32(len(o.Data))}, nil
	}
	pane := snapshot.ManifestPane{ID: "shell"}
	view := screen.History().SnapshotView()
	for i := range view.ChunkCount() {
		payload, err := vt.MarshalHistoryChunk(view.Chunk(i))
		ref, err := object(snapshot.HistoryChunk, payload, err)
		if err != nil {
			return err
		}
		pane.Sealed = append(pane.Sealed, ref)
	}
	var err error
	payload, err := vt.MarshalHistoryTail(view)
	if pane.Tail, err = object(snapshot.HistoryTail, payload, err); err != nil {
		return err
	}
	payload, err = screen.RecoveryTranscriptSnapshot().Marshal()
	if pane.Transcript, err = object(snapshot.RecoveryTranscript, payload, err); err != nil {
		return err
	}

	id, err := snapshot.NewIncarnationID(rand.Reader)
	if err != nil {
		return err
	}
	manifest, err := snapshot.MarshalManifest(snapshot.Manifest{
		Generation: 1, IncarnationID: id, Name: "work",
		Tabs: []snapshot.ManifestTab{{
			Cols: 20, Rows: 2, Focus: "shell", Tree: layout.NewTree("shell"),
			Panes: []snapshot.ManifestPane{pane},
		}},
	})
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
		IncarnationID: id, Name: "work", Generation: 1, Manifest: manifest, Objects: objects,
	}); err != nil {
		return err
	}
	record := snapshot.CheckpointRef{Generation: 1, ManifestDigest: snapshot.ManifestDigest(manifest)}

	// Load the recorded checkpoint and read the pane back.
	generation, err := repo.LoadCheckpoint(ctx, id, "work", record)
	if err != nil {
		return err
	}
	loaded, err := snapshot.UnmarshalManifest(generation.Manifest)
	if err != nil {
		return err
	}
	saved := loaded.Tabs[0].Panes[0]
	payloadOf := func(ref snapshot.ObjectRef) ([]byte, error) {
		_, payload, err := snapshot.UnmarshalObject(generation.Objects[ref.Digest])
		return payload, err
	}
	var sealed [][]byte
	for _, ref := range saved.Sealed {
		payload, err := payloadOf(ref)
		if err != nil {
			return err
		}
		sealed = append(sealed, payload)
	}
	tail, err := payloadOf(saved.Tail)
	if err != nil {
		return err
	}
	transcript, err := payloadOf(saved.Transcript)
	if err != nil {
		return err
	}
	restored, err := vt.NewScreenWithRecoveryTranscript(20, 2, history, sealed, tail, transcript)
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
