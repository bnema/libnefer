// Moved from nefervox (bnema.dev/nefervox), relicensed MIT by its owner.

// Package filestore keeps provider credentials in one auth.json file, readable
// by the user only. The JSON format and the provider keys are the ones nefervox
// writes and must not change; the path is chosen by the caller.
package filestore

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"bnema.dev/libnefer/ai"
	"bnema.dev/libnefer/ai/internal/atomicfile"
)

// Store implements ai.CredentialStore. Its lock is per Store: processes that
// write the file at the same time can lose an update.
type Store struct {
	Path string
	mu   sync.Mutex
}

var _ ai.CredentialStore = (*Store)(nil)

// New returns a store backed by the file at path. Use DefaultPath for the
// conventional location of an application.
func New(path string) *Store { return &Store{Path: path} }

// DefaultPath is $XDG_STATE_HOME/<app>/auth.json. A relative XDG_STATE_HOME is
// ignored, per the XDG spec; without an absolute one the base is
// ~/.local/state. It returns an error when neither can be determined, or when
// app is not a plain directory name.
func DefaultPath(app string) (string, error) {
	if app == "" || app == "." || app == ".." || strings.ContainsAny(app, `/\`) {
		return "", fmt.Errorf("filestore: invalid app name %q", app)
	}
	dir := os.Getenv("XDG_STATE_HOME")
	if !filepath.IsAbs(dir) {
		home, err := os.UserHomeDir()
		if err != nil {
			return "", fmt.Errorf("filestore: no state directory: %w", err)
		}
		dir = filepath.Join(home, ".local", "state")
	}
	return filepath.Join(dir, app, "auth.json"), nil
}

// Key is the auth.json key of a provider. It matches what nefervox writes:
// ai.Claude is stored as "anthropic". Other providers use their own name. Store
// methods apply it: pass them ai.Provider values, not keys.
func Key(p ai.Provider) string {
	if p == ai.Claude {
		return "anthropic"
	}
	return string(p)
}

// Get returns the provider's credential, stored under Key(provider).
func (s *Store) Get(provider ai.Provider) (ai.StoredCredential, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	all, err := s.read()
	if err != nil {
		return ai.StoredCredential{}, err
	}
	c, ok := all[Key(provider)]
	if !ok || c.APIKey == "" && (c.OAuth == nil || c.OAuth.AccessToken == "") {
		return ai.StoredCredential{}, ai.ErrNotLoggedIn
	}
	return c, nil
}

// Put replaces the provider's credential.
func (s *Store) Put(provider ai.Provider, c ai.StoredCredential) error {
	return s.update(func(all map[string]ai.StoredCredential) { all[Key(provider)] = c })
}

// Delete removes the provider's credential.
func (s *Store) Delete(provider ai.Provider) error {
	return s.update(func(all map[string]ai.StoredCredential) { delete(all, Key(provider)) })
}

// update re-reads the file under the lock, so concurrent changes to other
// providers are kept.
func (s *Store) update(f func(map[string]ai.StoredCredential)) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	all, err := s.read()
	if err != nil {
		return err
	}
	f(all)
	return s.write(all)
}

func (s *Store) read() (map[string]ai.StoredCredential, error) {
	all := map[string]ai.StoredCredential{}
	data, err := os.ReadFile(s.Path)
	if errors.Is(err, os.ErrNotExist) {
		return all, nil
	}
	if err != nil {
		return nil, err
	}
	if err := json.Unmarshal(data, &all); err != nil {
		return nil, fmt.Errorf("parse %s: %w", s.Path, err)
	}
	if all == nil { // the file holds null
		all = map[string]ai.StoredCredential{}
	}
	return all, nil
}

func (s *Store) write(all map[string]ai.StoredCredential) error {
	data, err := json.MarshalIndent(all, "", "  ")
	if err != nil {
		return err
	}
	return atomicfile.Write(s.Path, data)
}
