package store

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"syscall"

	"bnema.dev/libnefer/mux/snapshot"
)

// dirSet is a set of directories to sync, each once. A directory whose entries
// were found in place goes there: whoever created them may not have synced it.
type dirSet map[string]struct{}

func (s dirSet) add(dirs ...string) {
	for _, dir := range dirs {
		s[dir] = struct{}{}
	}
}

// addParentIfPresent records the parent of path when path already exists.
// Creating it later syncs the parent.
func (s dirSet) addParentIfPresent(path string) {
	if _, err := os.Lstat(path); err == nil {
		s.add(filepath.Dir(path))
	}
}

func (r *Repository) syncDirectories(dirs dirSet) error {
	for dir := range dirs {
		if err := r.syncDirectory(dir); err != nil && !r.foreignParent(dir, err) {
			return fmt.Errorf("sync snapshot directory: %w", err)
		}
	}
	return nil
}

// writeAccess is W_OK of access(2).
const writeAccess = 0x2

// foreignParent reports whether err is a refusal to sync the parent of the
// repository where this process cannot write either: it cannot have created the
// repository there, so it has no entry to make durable.
func (r *Repository) foreignParent(dir string, err error) bool {
	return dir == filepath.Dir(r.dir) && errors.Is(err, os.ErrPermission) &&
		errors.Is(syscall.Access(dir, writeAccess), os.ErrPermission)
}

// sessionDirectories lists the directories ensureSession creates, outermost
// first.
func (r *Repository) sessionDirectories(id snapshot.IncarnationID) []string {
	session := r.sessionPath(id)
	return []string{
		r.dir,
		filepath.Join(r.dir, repositorySessionsDir),
		session,
		filepath.Join(session, repositoryObjectsDir),
		filepath.Join(session, repositoryGenerations),
	}
}

// syncCheckpoint syncs every directory that leads to HEAD, the manifests and
// the given objects of an incarnation.
func (r *Repository) syncCheckpoint(id snapshot.IncarnationID, objects map[snapshot.Digest][]byte) error {
	dirs := dirSet{}
	for _, dir := range r.sessionDirectories(id) {
		dirs.add(dir, filepath.Dir(dir))
	}
	for digest := range objects {
		dirs.add(filepath.Dir(r.objectPath(id, digest)))
	}
	return r.syncDirectories(dirs)
}
