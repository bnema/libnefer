package store

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"bnema.dev/libnefer/mux/snapshot"
)

// Publish stores one generation of an incarnation. Generation 1 takes no
// parent; each next one follows the current HEAD and names it as parent.
// Publishing the current generation again with the same manifest succeeds
// without changes. Objects already referenced by the current generation may be
// left out; those given but not referenced are an error.
//
// A manifest of the next generation that HEAD does not name is the leftover of
// an interrupted Publish, and is replaced. Without HEAD a different manifest of
// generation 1 is refused: CollectIncarnationGarbage with a zero keep
// (&snapshot.CheckpointRef{}) removes it.
func (r *Repository) Publish(ctx context.Context, publication snapshot.Publication) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	key, err := incarnationKey(publication.IncarnationID)
	if err != nil {
		return err
	}
	lock := r.lockSession(key)
	defer r.unlockSession(lock)
	if err := ctx.Err(); err != nil {
		return err
	}

	refs, err := validatePublicationManifest(publication)
	if err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	// A replay may find a forward orphan left after publication but before its
	// caller recorded it. Accept it only after the canonical checkpoint loader has
	// revalidated the pointer digest, manifest, and every referenced object.
	if replayed, objects, err := r.unchangedPublication(ctx, publication); err != nil {
		return err
	} else if replayed {
		return r.syncCheckpoint(publication.IncarnationID, objects)
	}

	current, currentManifest, currentRefs, err := r.currentIncarnationPublication(ctx, publication)
	if err != nil {
		return err
	}
	if publication.Generation < current || publication.Generation > current+1 {
		return withKind(ErrConflict, fmt.Errorf("snapshot generation %d, current %d: immutable conflict", publication.Generation, current))
	}
	if publication.Generation == current {
		if !bytes.Equal(currentManifest, publication.Manifest) {
			return withKind(ErrConflict, fmt.Errorf("snapshot generation %d: immutable conflict", publication.Generation))
		}
		return nil
	}

	// HEAD vouches for the directories of the generation it names: they were
	// synced before it was written. Anything else found in place may be an
	// unsynced leftover, whose directory goes to pending.
	pending := dirSet{}
	if current == 0 {
		for _, dir := range r.sessionDirectories(publication.IncarnationID) {
			pending.addParentIfPresent(dir)
		}
	}
	seenShards := dirSet{}
	for digest := range currentRefs {
		seenShards.add(filepath.Dir(r.objectPath(publication.IncarnationID, digest)))
	}

	// Parent validation and all other publication checks above happen before
	// creating repository state. A rejected child must leave the authoritative
	// checkpoint and its storage byte-for-byte unchanged.
	if err := r.ensureSession(publication.IncarnationID); err != nil {
		return err
	}

	// Retained refs from the authoritative generation were verified when their
	// immutable files were installed. They are intentionally not re-read when a
	// producer supplies them again. Every other referenced object is checked
	// from disk once, or validated and installed from the supplied bytes.
	supplied, err := suppliedNecessaryObjects(refs, currentRefs, publication.Objects)
	if err != nil {
		return err
	}
	for digest, ref := range refs {
		if retainedObject(currentRefs, digest, ref) {
			continue
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		path := r.objectPath(publication.IncarnationID, digest)
		shard := filepath.Dir(path)
		if _, seen := seenShards[shard]; !seen {
			seenShards.add(shard)
			pending.addParentIfPresent(shard)
		}
		exists, err := r.verifyObjectFile(path, digest, ref)
		if err != nil {
			return fmt.Errorf("verify object %x: %w", digest, err)
		}
		if exists {
			pending.add(shard)
			continue
		}
		objects := supplied[digest]
		if len(objects) == 0 {
			return withKind(ErrCorrupt, fmt.Errorf("missing referenced object %x", digest))
		}
		object, err := r.validateSuppliedObject(objects, digest, ref)
		if err != nil {
			return err
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		if err := r.writeImmutable(path, object.Data, func(existing []byte) error {
			if r.objectDigest(existing) != digest || !validObject(existing, ref) {
				return withKind(ErrCorrupt, fmt.Errorf("existing immutable object is invalid"))
			}
			return nil
		}); err != nil {
			return fmt.Errorf("write object: %w", err)
		}
	}

	manifestPath := r.manifestPath(publication.IncarnationID, publication.Generation)
	existing, exists, err := r.readOptionalBounded(manifestPath)
	if err != nil {
		return err
	}
	switch {
	case !exists:
		if err := ctx.Err(); err != nil {
			return err
		}
		if err := r.writeImmutable(manifestPath, publication.Manifest, func(existing []byte) error {
			if !bytes.Equal(existing, publication.Manifest) {
				return withKind(ErrConflict, fmt.Errorf("manifest generation %d: immutable conflict", publication.Generation))
			}
			return nil
		}); err != nil {
			return fmt.Errorf("write manifest: %w", err)
		}
	case bytes.Equal(existing, publication.Manifest):
		pending.add(filepath.Dir(manifestPath))
	case current == 0:
		// Without HEAD, this manifest may have been the current one.
		return withKind(ErrConflict, fmt.Errorf("manifest generation %d: immutable conflict", publication.Generation))
	default:
		// HEAD names the parent, so nothing names this leftover.
		if err := ctx.Err(); err != nil {
			return err
		}
		if err := r.writeMutable(manifestPath, publication.Manifest); err != nil {
			return fmt.Errorf("replace manifest: %w", err)
		}
	}
	// No cancellation from here: the manifest is in place, so finish.
	if err := r.syncDirectories(pending); err != nil {
		return err
	}
	if err := r.writeMutable(r.headPath(publication.IncarnationID), marshalHead(publication.Generation, sha256.Sum256(publication.Manifest))); err != nil {
		return fmt.Errorf("write HEAD: %w", err)
	}
	return nil
}

// unchangedPublication validates an existing forward orphan through the same
// loader used for recovery. A corrupt replay must not be accepted merely
// because its manifest bytes happen to match the requested publication.
func (r *Repository) unchangedPublication(ctx context.Context, publication snapshot.Publication) (bool, map[snapshot.Digest][]byte, error) {
	generation, digest, err := r.readHead(publication.IncarnationID)
	_ = err // A missing or unreadable HEAD is not treated as a replay.
	if err != nil || generation != publication.Generation {
		return false, nil, nil
	}
	current, _, err := r.loadCheckpointLocked(ctx, publication.IncarnationID, publication.Name, snapshot.CheckpointRef{
		Generation:     generation,
		ManifestDigest: digest,
	})
	if err != nil {
		return false, nil, fmt.Errorf("validate replayed checkpoint: %w", err)
	}
	return bytes.Equal(current.Manifest, publication.Manifest), current.Objects, nil
}

func (r *Repository) currentIncarnationPublication(ctx context.Context, publication snapshot.Publication) (uint64, []byte, map[snapshot.Digest]snapshot.ObjectRef, error) {
	generation, digest, err := r.readHead(publication.IncarnationID)
	if errors.Is(err, os.ErrNotExist) {
		// A manifest of generation 1 has no parent.
		if publication.Generation != 1 {
			return 0, nil, nil, withKind(ErrConflict, fmt.Errorf("first snapshot generation must be 1 with no parent"))
		}
		return 0, nil, nil, nil
	}
	if err != nil {
		return 0, nil, nil, fmt.Errorf("read snapshot HEAD: %w", err)
	}
	data, err := r.readBounded(r.manifestPath(publication.IncarnationID, generation))
	if err != nil {
		return 0, nil, nil, fmt.Errorf("validate current checkpoint: %w", err)
	}
	if sha256.Sum256(data) != digest {
		return 0, nil, nil, withKind(ErrCorrupt, fmt.Errorf("validate current checkpoint: manifest digest mismatch"))
	}
	manifest, err := snapshot.UnmarshalManifest(data)
	if err != nil {
		return 0, nil, nil, manifestError(fmt.Errorf("validate current manifest: %w", err))
	}
	if manifest.IncarnationID != publication.IncarnationID || manifest.Generation != generation {
		return 0, nil, nil, withKind(ErrCorrupt, fmt.Errorf("current manifest identity mismatch"))
	}
	// Every child checkpoint is bound to the exact authoritative HEAD.
	if publication.Generation == generation+1 {
		wantParent := &snapshot.CheckpointRef{Generation: generation, ManifestDigest: digest}
		if !checkpointRefEqual(publication.ParentCheckpoint, wantParent) {
			return 0, nil, nil, withKind(ErrParentMismatch, fmt.Errorf("publication parent does not match current checkpoint"))
		}
	}
	refs := manifestRefs(manifest)
	if refs == nil || !withinGenerationBudget(len(data), refs) {
		return 0, nil, nil, withKind(ErrCorrupt, fmt.Errorf("invalid current generation"))
	}
	return generation, data, refs, ctx.Err()
}

func checkpointRefEqual(left, right *snapshot.CheckpointRef) bool {
	if left == nil || right == nil {
		return left == nil && right == nil
	}
	return *left == *right
}

func validatePublication(p snapshot.Publication) (map[snapshot.Digest]snapshot.ObjectRef, map[snapshot.Digest]snapshot.Object, error) {
	refs, err := validatePublicationManifest(p)
	if err != nil {
		return nil, nil, err
	}
	supplied, err := suppliedNecessaryObjects(refs, nil, p.Objects)
	if err != nil {
		return nil, nil, err
	}
	objects := make(map[snapshot.Digest]snapshot.Object, len(supplied))
	for digest, entries := range supplied {
		object, err := validateSuppliedObject(entries, digest, refs[digest])
		if err != nil {
			return nil, nil, err
		}
		objects[digest] = object
	}
	return refs, objects, nil
}

func validatePublicationManifest(p snapshot.Publication) (map[snapshot.Digest]snapshot.ObjectRef, error) {
	return validateManifest(p.Manifest, p.IncarnationID, p.Name, p.Generation, p.ParentCheckpoint)
}

func validateManifest(data []byte, incarnationID snapshot.IncarnationID, name string, generation uint64, parent *snapshot.CheckpointRef) (map[snapshot.Digest]snapshot.ObjectRef, error) {
	manifest, err := snapshot.UnmarshalManifest(data)
	if err != nil {
		return nil, fmt.Errorf("invalid manifest: %w", err)
	}
	if manifest.IncarnationID != incarnationID || manifest.Name != name || manifest.Generation != generation || generation == 0 || !checkpointRefEqual(manifest.ParentCheckpoint, parent) {
		return nil, fmt.Errorf("manifest identity, name, generation, or parent does not match publication")
	}
	refs := manifestRefs(manifest)
	if refs == nil {
		return nil, fmt.Errorf("conflicting manifest references")
	}
	if !withinGenerationBudget(len(data), refs) {
		return nil, fmt.Errorf("snapshot generation too large")
	}
	return refs, nil
}

// suppliedNecessaryObjects first rejects unreferenced input without inspecting
// its payload. Objects retained from currentRefs cannot affect publication and
// are left out so callers do not pay to hash or copy a full history again.
func suppliedNecessaryObjects(refs, currentRefs map[snapshot.Digest]snapshot.ObjectRef, supplied []snapshot.Object) (map[snapshot.Digest][]snapshot.Object, error) {
	out := make(map[snapshot.Digest][]snapshot.Object)
	for _, object := range supplied {
		if _, used := refs[object.Digest]; !used {
			return nil, fmt.Errorf("unreferenced object")
		}
		if retainedObject(currentRefs, object.Digest, refs[object.Digest]) {
			continue
		}
		out[object.Digest] = append(out[object.Digest], object)
	}
	return out, nil
}

func retainedObject(currentRefs map[snapshot.Digest]snapshot.ObjectRef, digest snapshot.Digest, ref snapshot.ObjectRef) bool {
	currentRef, ok := currentRefs[digest]
	return ok && currentRef == ref
}

func (r *Repository) validateSuppliedObject(objects []snapshot.Object, digest snapshot.Digest, ref snapshot.ObjectRef) (snapshot.Object, error) {
	return validateSuppliedObject(objects, digest, ref)
}

func validateSuppliedObject(objects []snapshot.Object, digest snapshot.Digest, ref snapshot.ObjectRef) (snapshot.Object, error) {
	object := objects[0]
	for _, candidate := range objects {
		actual := sha256.Sum256(candidate.Data)
		if actual != candidate.Digest || candidate.Digest != digest {
			return snapshot.Object{}, fmt.Errorf("object digest mismatch")
		}
		if !bytes.Equal(candidate.Data, object.Data) {
			return snapshot.Object{}, fmt.Errorf("conflicting object")
		}
	}
	kind, err := snapshot.PreflightObject(object.Data)
	if err != nil || kind != ref.Kind || len(object.Data) != int(ref.Size) {
		return snapshot.Object{}, fmt.Errorf("invalid object envelope")
	}
	return snapshot.Object{Digest: digest, Data: append([]byte(nil), object.Data...)}, nil
}

func withinGenerationBudget(manifestSize int, refs map[snapshot.Digest]snapshot.ObjectRef) bool {
	if manifestSize < 0 || manifestSize > maxRepositoryRead {
		return false
	}
	total := uint64(manifestSize)
	for _, ref := range refs {
		if uint64(ref.Size) > uint64(maxRepositoryRead)-total {
			return false
		}
		total += uint64(ref.Size)
	}
	return true
}

func manifestRefs(manifest snapshot.Manifest) map[snapshot.Digest]snapshot.ObjectRef {
	refs := make(map[snapshot.Digest]snapshot.ObjectRef)
	add := func(ref snapshot.ObjectRef) bool {
		if old, ok := refs[ref.Digest]; ok && old != ref {
			return false
		}
		refs[ref.Digest] = ref
		return true
	}
	for _, tab := range manifest.Tabs {
		for _, pane := range tab.Panes {
			for _, ref := range pane.Sealed {
				if !add(ref) {
					return nil
				}
			}
			if !add(pane.Tail) || !add(pane.Transcript) {
				return nil
			}
		}
	}
	return refs
}

func validObject(data []byte, ref snapshot.ObjectRef) bool {
	kind, err := snapshot.PreflightObject(data)
	return err == nil && kind == ref.Kind && len(data) == int(ref.Size)
}

func (r *Repository) objectDigest(data []byte) snapshot.Digest {
	return sha256.Sum256(data)
}

func (r *Repository) verifyObjectFile(path string, digest snapshot.Digest, ref snapshot.ObjectRef) (bool, error) {
	data, exists, err := r.readOptionalBounded(path)
	if err != nil || !exists {
		return exists, err
	}
	if r.objectDigest(data) != digest || !validObject(data, ref) {
		return true, withKind(ErrCorrupt, fmt.Errorf("existing immutable object is invalid"))
	}
	return true, nil
}
