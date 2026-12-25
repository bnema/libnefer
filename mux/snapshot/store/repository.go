// Package store keeps the checkpoint generations of package snapshot in a
// private directory, one namespace per incarnation:
//
//	sessions/<incarnation>/HEAD
//	sessions/<incarnation>/generations/<generation>.manifest
//	sessions/<incarnation>/objects/<xx>/<sha256>
//
// A first Publish has generation 1 and no parent. Each next one has the
// following generation and the current checkpoint as parent. The caller records
// the CheckpointRef of a successful publication (its generation and
// snapshot.ManifestDigest) and gives it to LoadCheckpoint. The package example
// shows the whole sequence.
//
// Locking: the caller needs one lock of its own, per incarnation, that covers
// both "publish, then record the reference" and "read the record, then collect
// or reconcile". A collection that runs between a publication and its record
// still has the older reference, and removes the new checkpoint. The same holds
// for a nil keep: collecting between the first publication and its record
// removes the whole incarnation.
//
// A save of the record that returns an error has an unknown outcome: the new
// reference may be on disk. Before reconciling, collecting or publishing another
// content, save the same reference again, or read the durable record back.
// Otherwise a Publish of the same generation can replace the manifest that the
// record names.
//
// Undo: once it is known that the record of a publication was not written,
// CollectIncarnationGarbage with the recorded reference, or a zero one
// (&snapshot.CheckpointRef{}) when nothing was recorded, puts HEAD back and
// removes the newer generation. The next Publish of that generation then
// succeeds.
//
// Concurrency: the methods of a Repository are safe for concurrent use, and
// those that take an incarnation run one at a time for it. SnapshotIncarnations
// takes no lock. Nothing coordinates two Repository values or two processes on
// the same directory: give a directory a single writer.
//
// Durability: every file is written to a temporary name and synced before it is
// linked or renamed into place, and the directory is synced after. Publish
// replaces HEAD last. Objects are never overwritten, nor is a manifest that
// HEAD names. Before Publish or ReconcileCheckpoint writes HEAD, the
// directories holding reused files and directories are synced, except those of
// the generation HEAD already names, and a parent of the repository that this
// process can neither read nor write. Publishing the current generation again
// syncs the directories of its whole checkpoint, and ReconcileCheckpoint on a
// matching HEAD those of the incarnation and its manifests. The removals that a
// collection makes among objects and temporary files are not all synced: after
// a crash, the next collection removes them again. Missing directories above the
// repository are synced by the call that creates them only: if it fails there,
// a later call does not sync those above the parent of the repository.
package store

import (
	"errors"
	"fmt"
	"log/slog"
	"path/filepath"
	"sync"
)

const (
	repositorySessionsDir = "sessions"
	repositoryObjectsDir  = "objects"
	repositoryGenerations = "generations"
	repositoryHead        = "HEAD"
	generationWidth       = 20
	maxRepositoryRead     = maxSnapshotFileSize
)

// Repository is the crash-safe, content-addressed session snapshot store.
type Repository struct {
	dir string
	log *slog.Logger

	// sessionStateMu owns locks. A caller retains a reference before it waits
	// on a session mutex, so an idle entry can never be removed while a waiter
	// still holds its old mutex.
	sessionStateMu sync.Mutex
	locks          map[string]*sessionMutex
}

// New returns a repository rooted at dir, made absolute against the working
// directory and cleaned. An empty dir and the filesystem root are refused. It
// creates nothing before the first publication. It reports garbage collection
// to log; a nil log discards those messages.
func New(dir string, log *slog.Logger) (*Repository, error) {
	if dir == "" {
		return nil, errors.New("snapshot: empty repository directory")
	}
	dir, err := filepath.Abs(dir)
	if err != nil {
		return nil, fmt.Errorf("snapshot repository directory: %w", err)
	}
	if filepath.Dir(dir) == dir {
		return nil, errors.New("snapshot: the filesystem root cannot be a repository")
	}
	if log == nil {
		log = slog.New(slog.DiscardHandler)
	}
	return &Repository{
		dir:   dir,
		log:   log,
		locks: make(map[string]*sessionMutex),
	}, nil
}

// sessionMutex is retained by each waiter. That reference makes eviction
// safe: a new caller cannot lock a replacement mutex until all users of the
// prior mutex have left it.
type sessionMutex struct {
	key        string
	mu         sync.Mutex
	references int
}

func (r *Repository) lockSession(key string) *sessionMutex {
	r.sessionStateMu.Lock()
	lock := r.locks[key]
	if lock == nil {
		lock = &sessionMutex{key: key}
		r.locks[key] = lock
	}
	lock.references++
	r.sessionStateMu.Unlock()
	lock.mu.Lock()
	return lock
}

func (r *Repository) unlockSession(lock *sessionMutex) {
	lock.mu.Unlock()
	r.releaseSessionReference(lock)
}

func (r *Repository) releaseSessionReference(lock *sessionMutex) {
	r.sessionStateMu.Lock()
	lock.references--
	if lock.references < 0 {
		r.sessionStateMu.Unlock()
		panic("snapshot: release of unretained session lock")
	}
	if lock.references == 0 {
		if r.locks[lock.key] != lock {
			r.sessionStateMu.Unlock()
			panic("snapshot: session lock registry mismatch")
		}
		delete(r.locks, lock.key)
	}
	r.sessionStateMu.Unlock()
}
