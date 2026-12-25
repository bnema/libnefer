package store

import (
	"context"
	"crypto/sha256"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"bnema.dev/libnefer/mux/snapshot"
)

func TestRepositoryPublishRevalidatesUnchangedTenThousandObjectHistory(t *testing.T) {
	const historyObjects = 10_000

	repo := newRepository(t, privateDir(t))
	first, second := largeIncrementalPublications(t, "named", historyObjects)
	seedCompletePublication(t, repo, first)

	if err := repo.Publish(context.Background(), second); err != nil {
		t.Fatal(err)
	}

	// Replaying the current generation revalidates every referenced immutable
	// object before accepting it. That is required for a forward orphan retry:
	// the caller must not record a checkpoint whose files were damaged
	// after its original publication.
	if err := repo.Publish(context.Background(), second); err != nil {
		t.Fatal(err)
	}

	got, err := loadPublication(context.Background(), repo, second)
	if err != nil {
		t.Fatal(err)
	}
	if got.Generation != second.Generation {
		t.Fatalf("published generation = %d, want %d", got.Generation, second.Generation)
	}
}

func BenchmarkRepositoryPublishUnchangedTenThousandObjectHistory(b *testing.B) {
	first, second := largeIncrementalPublications(b, "named", 10_000)
	repo := newRepository(b, filepath.Join(b.TempDir(), "private"))
	seedCompletePublication(b, repo, first)
	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		if err := repo.Publish(context.Background(), second); err != nil {
			b.Fatal(err)
		}
	}
	b.StopTimer()
}

func largeIncrementalPublications(t testing.TB, name string, count int) (snapshot.Publication, snapshot.Publication) {
	t.Helper()
	id := testIncarnationID(name)
	sealed := make([]snapshot.ObjectRef, 0, count)
	objects := make([]snapshot.Object, 0, count+2)
	for i := range count {
		object, err := snapshot.MarshalObject(snapshot.HistoryChunk, canonicalHistoryBlob(t, fmt.Sprintf("history-%d", i)))
		if err != nil {
			t.Fatal(err)
		}
		sealed = append(sealed, snapshot.ObjectRef{Kind: snapshot.HistoryChunk, Digest: object.Digest, Size: uint32(len(object.Data))})
		objects = append(objects, object)
	}
	makePublication := func(generation uint64, parent *snapshot.CheckpointRef, tailPayload, transcriptPayload string) snapshot.Publication {
		t.Helper()
		tail, err := snapshot.MarshalObject(snapshot.HistoryTail, canonicalHistoryBlob(t, tailPayload))
		if err != nil {
			t.Fatal(err)
		}
		transcript, err := snapshot.MarshalObject(snapshot.RecoveryTranscript, canonicalHistoryBlob(t, transcriptPayload))
		if err != nil {
			t.Fatal(err)
		}
		manifest, err := snapshot.MarshalManifest(snapshot.Manifest{Generation: generation, IncarnationID: id, ParentCheckpoint: parent, Name: name, Tabs: []snapshot.ManifestTab{{Cols: 1, Rows: 1, Panes: []snapshot.ManifestPane{{ID: "p", Sealed: sealed, Tail: snapshot.ObjectRef{Kind: snapshot.HistoryTail, Digest: tail.Digest, Size: uint32(len(tail.Data))}, Transcript: snapshot.ObjectRef{Kind: snapshot.RecoveryTranscript, Digest: transcript.Digest, Size: uint32(len(transcript.Data))}}}}}})
		if err != nil {
			t.Fatal(err)
		}
		return snapshot.Publication{IncarnationID: id, Name: name, Generation: generation, ParentCheckpoint: parent, Manifest: manifest, Objects: append(append([]snapshot.Object(nil), objects...), tail, transcript)}
	}
	first := makePublication(1, nil, "tail-1", "transcript-1")
	parent := &snapshot.CheckpointRef{Generation: 1, ManifestDigest: sha256.Sum256(first.Manifest)}
	return first, makePublication(2, parent, "tail-2", "transcript-2")
}

func seedCompletePublication(t testing.TB, repo *Repository, publication snapshot.Publication) {
	t.Helper()
	if err := repo.ensureSession(publication.IncarnationID); err != nil {
		t.Fatal(err)
	}
	manifest, err := snapshot.UnmarshalManifest(publication.Manifest)
	if err != nil {
		t.Fatal(err)
	}
	for _, object := range publication.Objects {
		if err := os.MkdirAll(filepath.Dir(repo.objectPath(publication.IncarnationID, object.Digest)), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(repo.objectPath(publication.IncarnationID, object.Digest), object.Data, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(repo.manifestPath(publication.IncarnationID, publication.Generation), publication.Manifest, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(repo.headPath(publication.IncarnationID), marshalHead(publication.Generation, sha256.Sum256(publication.Manifest)), 0o600); err != nil {
		t.Fatal(err)
	}
	if refs := manifestRefs(manifest); refs == nil {
		t.Fatal("invalid seeded manifest")
	}
}
