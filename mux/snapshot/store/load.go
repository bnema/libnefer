package store

import (
	"context"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"bnema.dev/libnefer/mux/snapshot"
)

// Current returns the checkpoint that HEAD names, or an error matching
// os.ErrNotExist when there is none and ErrInvalidHEAD when HEAD is damaged.
// Only HEAD is read: neither the manifest nor the objects are checked, which
// LoadCheckpoint does.
//
// A program stopped between Publish and its own record of the reference finds
// the new checkpoint with it, and the parent in the loaded generation.
func (r *Repository) Current(ctx context.Context, id snapshot.IncarnationID) (snapshot.CheckpointRef, error) {
	if err := ctx.Err(); err != nil {
		return snapshot.CheckpointRef{}, err
	}
	key, err := incarnationKey(id)
	if err != nil {
		return snapshot.CheckpointRef{}, err
	}
	lock := r.lockSession(key)
	defer r.unlockSession(lock)
	generation, digest, err := r.readHead(id)
	if err != nil {
		return snapshot.CheckpointRef{}, err
	}
	return snapshot.CheckpointRef{Generation: generation, ManifestDigest: digest}, nil
}

// LoadCheckpoint returns the generation ref names, after checking the digests
// of its manifest and objects and the framing of each object, which it does not
// inflate. It does not read HEAD. name is copied to the result and not compared
// with the manifest.
func (r *Repository) LoadCheckpoint(ctx context.Context, id snapshot.IncarnationID, name string, ref snapshot.CheckpointRef) (snapshot.Generation, error) {
	if err := ctx.Err(); err != nil {
		return snapshot.Generation{}, err
	}
	key, err := incarnationKey(id)
	if err != nil {
		return snapshot.Generation{}, err
	}
	lock := r.lockSession(key)
	defer r.unlockSession(lock)
	generation, _, err := r.loadCheckpointLocked(ctx, id, name, ref)
	return generation, err
}

func (r *Repository) loadCheckpointLocked(ctx context.Context, id snapshot.IncarnationID, name string, ref snapshot.CheckpointRef) (snapshot.Generation, snapshot.Manifest, error) {
	if ref.Generation == 0 || ref.ManifestDigest == ([32]byte{}) {
		return snapshot.Generation{}, snapshot.Manifest{}, fmt.Errorf("invalid checkpoint reference")
	}
	data, err := r.readBounded(r.manifestPath(id, ref.Generation))
	if err != nil {
		return snapshot.Generation{}, snapshot.Manifest{}, err
	}
	if sha256.Sum256(data) != ref.ManifestDigest {
		return snapshot.Generation{}, snapshot.Manifest{}, withKind(ErrCorrupt, fmt.Errorf("manifest digest mismatch"))
	}
	manifest, err := snapshot.UnmarshalManifest(data)
	if err != nil {
		return snapshot.Generation{}, snapshot.Manifest{}, manifestError(fmt.Errorf("invalid manifest: %w", err))
	}
	if manifest.IncarnationID != id || manifest.Generation != ref.Generation {
		return snapshot.Generation{}, snapshot.Manifest{}, withKind(ErrCorrupt, fmt.Errorf("invalid manifest"))
	}
	refs := manifestRefs(manifest)
	if refs == nil || !withinGenerationBudget(len(data), refs) {
		return snapshot.Generation{}, snapshot.Manifest{}, withKind(ErrCorrupt, fmt.Errorf("snapshot generation too large"))
	}
	objects := make(map[snapshot.Digest][]byte, len(refs))
	for digest, objectRef := range refs {
		if err := ctx.Err(); err != nil {
			return snapshot.Generation{}, snapshot.Manifest{}, err
		}
		object, err := r.readBounded(r.objectPath(id, digest))
		if errors.Is(err, os.ErrNotExist) {
			err = withKind(ErrCorrupt, err)
		}
		if err != nil {
			return snapshot.Generation{}, snapshot.Manifest{}, err
		}
		if sha256.Sum256(object) != digest || !validObject(object, objectRef) {
			return snapshot.Generation{}, snapshot.Manifest{}, withKind(ErrCorrupt, fmt.Errorf("invalid object"))
		}
		objects[digest] = object
	}
	return snapshot.Generation{IncarnationID: id, Name: name, Generation: ref.Generation, ParentCheckpoint: manifest.ParentCheckpoint, Manifest: data, Objects: objects}, manifest, nil
}

// ReconcileCheckpoint makes HEAD name ref, the checkpoint the caller has
// recorded. It validates ref before writing HEAD. A HEAD that already names ref
// is left alone, without validating anything; the directories of the
// incarnation and of its manifests are synced.
func (r *Repository) ReconcileCheckpoint(ctx context.Context, id snapshot.IncarnationID, ref snapshot.CheckpointRef) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	key, err := incarnationKey(id)
	if err != nil {
		return err
	}
	lock := r.lockSession(key)
	defer r.unlockSession(lock)
	// HEAD normally already names the committed checkpoint. Skip the full
	// reload and the rewrite then; only a divergent or unreadable HEAD
	// needs repair, and repair still validates the checkpoint first.
	if generation, digest, err := r.readHead(id); err == nil && generation == ref.Generation && digest == ref.ManifestDigest {
		// Publish syncs what HEAD needs before writing it, so only the rename
		// of HEAD is in doubt. The generations are cheap to sync with it.
		return r.syncDirectories(dirSet{r.sessionPath(id): {}, filepath.Dir(r.manifestPath(id, generation)): {}})
	}
	checkpoint, manifest, err := r.loadCheckpointLocked(ctx, id, "", ref)
	if err != nil {
		return fmt.Errorf("validate checkpoint before HEAD repair: %w", err)
	}
	if manifest.Name == "" {
		return withKind(ErrCorrupt, fmt.Errorf("validate checkpoint before HEAD repair: invalid manifest name"))
	}
	if err := r.syncCheckpoint(id, checkpoint.Objects); err != nil {
		return err
	}
	return r.writeMutable(r.headPath(id), marshalHead(ref.Generation, ref.ManifestDigest))
}

func marshalHead(generation uint64, digest snapshot.Digest) []byte {
	out := make([]byte, 4+8+sha256.Size)
	copy(out, "VEVH")
	binary.BigEndian.PutUint64(out[4:12], generation)
	copy(out[12:], digest[:])
	return out
}
func (r *Repository) readHead(id snapshot.IncarnationID) (uint64, snapshot.Digest, error) {
	return r.readHeadWithRoot(nil, id)
}

func (r *Repository) readHeadWithRoot(root *os.Root, id snapshot.IncarnationID) (uint64, snapshot.Digest, error) {
	return r.readHeadAt(root, r.headPath(id))
}

func (r *Repository) readHeadAt(root *os.Root, path string) (uint64, snapshot.Digest, error) {
	var data []byte
	var err error
	if root == nil {
		data, err = r.readBounded(path)
	} else {
		data, err = r.readBoundedRoot(root, path)
	}
	if err != nil {
		return 0, snapshot.Digest{}, err
	}
	if len(data) != 4+8+sha256.Size || string(data[:4]) != "VEVH" {
		return 0, snapshot.Digest{}, ErrInvalidHEAD
	}
	generation := binary.BigEndian.Uint64(data[4:12])
	var digest snapshot.Digest
	copy(digest[:], data[12:])
	if generation == 0 {
		return 0, snapshot.Digest{}, ErrInvalidHEAD
	}
	return generation, digest, nil
}
