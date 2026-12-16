// Moved from nefervox (bnema.dev/nefervox), relicensed MIT by its owner.

// Package filestore keeps provider credentials in
// $XDG_STATE_HOME/nefervox/auth.json, readable by the user only. The path and
// the JSON format are shared with nefervox and must not change.
package filestore

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"

	"bnema.dev/libnefer/ai"
	"bnema.dev/libnefer/ai/internal/atomicfile"
)

// Store implements ai.CredentialStore.
type Store struct {
	Path string
	mu   sync.Mutex
}

var _ ai.CredentialStore = (*Store)(nil)

// New uses DefaultPath.
func New() *Store { return &Store{Path: DefaultPath()} }

// DefaultPath is $XDG_STATE_HOME/nefervox/auth.json.
func DefaultPath() string {
	dir := os.Getenv("XDG_STATE_HOME")
	if dir == "" {
		home, _ := os.UserHomeDir()
		dir = filepath.Join(home, ".local", "state")
	}
	return filepath.Join(dir, "nefervox", "auth.json")
}

// Get returns the provider's credential.
func (s *Store) Get(provider ai.Provider) (ai.StoredCredential, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	all, err := s.read()
	if err != nil {
		return ai.StoredCredential{}, err
	}
	c, ok := all[provider]
	if !ok || c.APIKey == "" && (c.OAuth == nil || c.OAuth.AccessToken == "") {
		return ai.StoredCredential{}, ai.ErrNotLoggedIn
	}
	return c, nil
}

// Put replaces the provider's credential.
func (s *Store) Put(provider ai.Provider, c ai.StoredCredential) error {
	return s.update(func(all map[ai.Provider]ai.StoredCredential) { all[provider] = c })
}

// Delete removes the provider's credential.
func (s *Store) Delete(provider ai.Provider) error {
	return s.update(func(all map[ai.Provider]ai.StoredCredential) { delete(all, provider) })
}

// update re-reads the file under the lock, so concurrent changes to other
// providers are kept.
func (s *Store) update(f func(map[ai.Provider]ai.StoredCredential)) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	all, err := s.read()
	if err != nil {
		return err
	}
	f(all)
	return s.write(all)
}

func (s *Store) read() (map[ai.Provider]ai.StoredCredential, error) {
	all := map[ai.Provider]ai.StoredCredential{}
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
		all = map[ai.Provider]ai.StoredCredential{}
	}
	return all, nil
}

func (s *Store) write(all map[ai.Provider]ai.StoredCredential) error {
	data, err := json.MarshalIndent(all, "", "  ")
	if err != nil {
		return err
	}
	return atomicfile.Write(s.Path, data)
}
