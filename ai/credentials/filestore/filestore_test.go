// Moved from nefervox (bnema.dev/nefervox), relicensed MIT by its owner.

package filestore

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"bnema.dev/libnefer/ai"
)

func TestPutGetDelete(t *testing.T) {
	s := &Store{Path: filepath.Join(t.TempDir(), "sub", "auth.json")}
	_, err := s.Get(ai.Provider("openai"))
	require.ErrorIs(t, err, ai.ErrNotLoggedIn)

	require.NoError(t, s.Put(ai.Provider("openai"), ai.StoredCredential{APIKey: "k"}))
	require.NoError(t, s.Put(ai.Provider("chatgpt"), ai.StoredCredential{OAuth: &ai.OAuthToken{AccessToken: "a"}}))
	c, err := s.Get(ai.Provider("openai"))
	require.NoError(t, err)
	assert.Equal(t, "k", c.APIKey)

	info, err := os.Stat(s.Path)
	require.NoError(t, err)
	assert.Equal(t, os.FileMode(0o600), info.Mode().Perm())

	require.NoError(t, s.Delete(ai.Provider("openai")))
	_, err = s.Get(ai.Provider("openai"))
	require.ErrorIs(t, err, ai.ErrNotLoggedIn)
	c, err = s.Get(ai.Provider("chatgpt"))
	require.NoError(t, err)
	assert.Equal(t, "a", c.OAuth.AccessToken)
}

func TestEmptyCredentialIsNotLoggedIn(t *testing.T) {
	s := &Store{Path: filepath.Join(t.TempDir(), "auth.json")}
	require.NoError(t, s.Put(ai.Provider("chatgpt"), ai.StoredCredential{OAuth: &ai.OAuthToken{}}))
	_, err := s.Get(ai.Provider("chatgpt"))
	assert.ErrorIs(t, err, ai.ErrNotLoggedIn)
}

func TestNullFileIsEmpty(t *testing.T) {
	s := &Store{Path: filepath.Join(t.TempDir(), "auth.json")}
	require.NoError(t, os.WriteFile(s.Path, []byte("null"), 0o600))
	require.NoError(t, s.Put(ai.Provider("openai"), ai.StoredCredential{APIKey: "k"}))
	c, err := s.Get(ai.Provider("openai"))
	require.NoError(t, err)
	assert.Equal(t, "k", c.APIKey)
}

// The fixture is what nefervox's filestore wrote for these credentials before
// the move. Reading it and writing it back must be byte-identical.
func TestNefervoxFormatFixture(t *testing.T) {
	want, err := os.ReadFile(filepath.Join("testdata", "auth.json"))
	require.NoError(t, err)
	s := &Store{Path: filepath.Join(t.TempDir(), "auth.json")}
	require.NoError(t, os.WriteFile(s.Path, want, 0o600))

	c, err := s.Get("chatgpt")
	require.NoError(t, err)
	require.NotNil(t, c.OAuth)
	assert.Equal(t, "fixture-chatgpt-access", c.OAuth.AccessToken)
	assert.Equal(t, "fixture-chatgpt-refresh", c.OAuth.RefreshToken)
	assert.Equal(t, "fixture-id-token", c.OAuth.IDToken)
	assert.Equal(t, "fixture-account", c.OAuth.AccountID)
	assert.Equal(t, time.Date(2026, 12, 16, 10, 0, 0, 0, time.UTC), c.OAuth.Expiry)
	c, err = s.Get("anthropic")
	require.NoError(t, err)
	assert.Equal(t, "fixture-claude-access", c.OAuth.AccessToken)
	c, err = s.Get("openai")
	require.NoError(t, err)
	assert.Equal(t, "sk-fixture-key", c.APIKey)

	// A rewrite through Put keeps every other entry and the exact format.
	require.NoError(t, s.Put("openai", c))
	got, err := os.ReadFile(s.Path)
	require.NoError(t, err)
	assert.Equal(t, string(want), string(got))
}

func TestDefaultPath(t *testing.T) {
	t.Setenv("XDG_STATE_HOME", "/state")
	assert.Equal(t, "/state/nefervox/auth.json", DefaultPath())
	t.Setenv("XDG_STATE_HOME", "")
	t.Setenv("HOME", "/home/u")
	assert.Equal(t, "/home/u/.local/state/nefervox/auth.json", DefaultPath())
}
