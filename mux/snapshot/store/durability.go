package store

import (
	"fmt"
	"os"
	"path/filepath"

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
		if err := r.syncDirectory(dir); err != nil {
			return fmt.Errorf("sync snapshot directory: %w", err)
		}
	}
	return nil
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
