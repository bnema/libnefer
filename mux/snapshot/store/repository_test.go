package store

import (
	"context"
	"crypto/sha256"
	"testing"

	"bnema.dev/libnefer/mux/snapshot"
)

func TestRepositoryPublishesAndLoadsCompleteGeneration(t *testing.T) {
	t.Parallel()
	dir := privateDir(t)
	repo := newRepository(t, dir)
	pub := repositoryPublication(t, "named", 1, []byte("state"))
	if err := repo.Publish(context.Background(), pub); err != nil {
		t.Fatalf("Publish: %v", err)
	}
	got, err := loadPublication(context.Background(), repo, pub)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if got.Name != "named" || got.Generation != 1 || len(got.Objects) != 2 {
		t.Fatalf("Load = %#v", got)
	}
}

func loadPublication(ctx context.Context, repo *Repository, publication snapshot.Publication) (snapshot.Generation, error) {
	return repo.LoadCheckpoint(ctx, publication.IncarnationID, publication.Name, snapshot.CheckpointRef{
		Generation:     publication.Generation,
		ManifestDigest: snapshot.ManifestDigest(publication.Manifest),
	})
}

func repositoryPublicationAfter(t *testing.T, repo *Repository, name string, generation uint64, payload []byte) snapshot.Publication {
	t.Helper()
	return publicationWithCurrentParent(t, repo, repositoryPublication(t, name, generation, payload))
}

// publicationWithCurrentParent requires repositories to contain HEAD for every
// publication after generation one. Callers such as prepareHeadStage and
// seedCompletePublication must seed or publish the parent generation first.
func publicationWithCurrentParent(t *testing.T, repo *Repository, publication snapshot.Publication) snapshot.Publication {
	t.Helper()
	if publication.Generation == 1 {
		return publication
	}
	currentGeneration, digest, err := repo.readHead(publication.IncarnationID)
	if err != nil {
		t.Fatalf("read parent HEAD: %v", err)
	}
	parent := &snapshot.CheckpointRef{Generation: currentGeneration, ManifestDigest: digest}
	manifest, err := snapshot.UnmarshalManifest(publication.Manifest)
	if err != nil {
		t.Fatal(err)
	}
	manifest.ParentCheckpoint = parent
	publication.Manifest, err = snapshot.MarshalManifest(manifest)
	if err != nil {
		t.Fatal(err)
	}
	publication.ParentCheckpoint = parent
	return publication
}

func repositoryPublication(t *testing.T, name string, generation uint64, payload []byte) snapshot.Publication {
	t.Helper()
	id := testIncarnationID(name)
	tail, err := snapshot.MarshalObject(snapshot.HistoryTail, canonicalHistoryBlob(t, string(payload)))
	if err != nil {
		t.Fatal(err)
	}
	transcript, err := snapshot.MarshalObject(snapshot.RecoveryTranscript, canonicalHistoryBlob(t, "transcript"))
	if err != nil {
		t.Fatal(err)
	}
	manifest, err := snapshot.MarshalManifest(snapshot.Manifest{Generation: generation, IncarnationID: id, Name: name, Tabs: []snapshot.ManifestTab{{Cols: 1, Rows: 1, Panes: []snapshot.ManifestPane{{ID: "p", Tail: snapshot.ObjectRef{Kind: snapshot.HistoryTail, Digest: tail.Digest, Size: uint32(len(tail.Data))}, Transcript: snapshot.ObjectRef{Kind: snapshot.RecoveryTranscript, Digest: transcript.Digest, Size: uint32(len(transcript.Data))}}}}}})
	if err != nil {
		t.Fatal(err)
	}
	return snapshot.Publication{IncarnationID: id, Name: name, Generation: generation, Manifest: manifest, Objects: []snapshot.Object{tail, transcript}}
}

func testIncarnationID(name string) snapshot.IncarnationID {
	digest := sha256.Sum256([]byte("test incarnation: " + name))
	var id snapshot.IncarnationID
	copy(id[:], digest[:])
	return id
}
