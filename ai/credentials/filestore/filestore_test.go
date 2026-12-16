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
	// The nefervox file stores Claude under "anthropic"; callers use ai.Claude.
	c, err = s.Get(ai.Claude)
	require.NoError(t, err)
	assert.Equal(t, "fixture-claude-access", c.OAuth.AccessToken)
	c, err = s.Get(ai.ChatGPT)
	require.NoError(t, err)
	assert.Equal(t, "fixture-chatgpt-access", c.OAuth.AccessToken)
	c, err = s.Get("openai")
	require.NoError(t, err)
	assert.Equal(t, "sk-fixture-key", c.APIKey)

	// A rewrite through Put keeps every other entry and the exact format.
	require.NoError(t, s.Put("openai", c))
	cl, err := s.Get(ai.Claude)
	require.NoError(t, err)
	require.NoError(t, s.Put(ai.Claude, cl))
	got, err := os.ReadFile(s.Path)
	require.NoError(t, err)
	assert.Equal(t, string(want), string(got))
}

func TestKey(t *testing.T) {
	assert.Equal(t, "anthropic", Key(ai.Claude))
	assert.Equal(t, "chatgpt", Key(ai.ChatGPT))
	assert.Equal(t, "openai", Key("openai"))
}

// Claude is written under the nefervox key, never under "claude".
func TestClaudeIsStoredUnderAnthropic(t *testing.T) {
	s := New(filepath.Join(t.TempDir(), "auth.json"))
	require.NoError(t, s.Put(ai.Claude, ai.StoredCredential{OAuth: &ai.OAuthToken{AccessToken: "a"}}))
	raw, err := os.ReadFile(s.Path)
	require.NoError(t, err)
	assert.Contains(t, string(raw), `"anthropic"`)
	assert.NotContains(t, string(raw), `"claude"`)
	require.NoError(t, s.Delete(ai.Claude))
	_, err = s.Get(ai.Claude)
	assert.ErrorIs(t, err, ai.ErrNotLoggedIn)
}

func TestNewUsesPath(t *testing.T) {
	assert.Equal(t, "/x/auth.json", New("/x/auth.json").Path)
}

func TestDefaultPath(t *testing.T) {
	t.Setenv("XDG_STATE_HOME", "/state")
	got, err := DefaultPath("myapp")
	require.NoError(t, err)
	assert.Equal(t, "/state/myapp/auth.json", got)

	// A relative XDG_STATE_HOME is ignored.
	t.Setenv("XDG_STATE_HOME", "relative/state")
	t.Setenv("HOME", "/home/u")
	got, err = DefaultPath("myapp")
	require.NoError(t, err)
	assert.Equal(t, "/home/u/.local/state/myapp/auth.json", got)

	t.Setenv("XDG_STATE_HOME", "")
	got, err = DefaultPath("nefervox")
	require.NoError(t, err)
	assert.Equal(t, "/home/u/.local/state/nefervox/auth.json", got)
}

func TestDefaultPathErrors(t *testing.T) {
	t.Setenv("XDG_STATE_HOME", "")
	t.Setenv("HOME", "")
	_, err := DefaultPath("myapp")
	assert.Error(t, err, "no XDG_STATE_HOME and no home")

	t.Setenv("HOME", "/home/u")
	for _, app := range []string{"", ".", "..", "a/b", `a\b`} {
		_, err := DefaultPath(app)
		assert.Error(t, err, app)
	}
}
