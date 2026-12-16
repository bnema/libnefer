// Moved from nefervox (bnema.dev/nefervox), relicensed MIT by its owner.

package oauth

import (
	"bytes"
	"context"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"bnema.dev/libnefer/ai"
	"bnema.dev/libnefer/ai/credentials/filestore"
	aimocks "bnema.dev/libnefer/ai/internal/mocks/ai"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
)

func tokenServer(t *testing.T, form *url.Values, body string, status int) *httptest.Server {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !assert.NoError(t, r.ParseForm()) {
			return
		}
		*form = r.PostForm
		w.WriteHeader(status)
		_, _ = io.WriteString(w, body)
	}))
	t.Cleanup(srv.Close)
	return srv
}
func TestSourceValidToken(t *testing.T) {
	store := aimocks.NewMockCredentialStore(t)
	store.EXPECT().Get(ai.Provider("chatgpt")).Return(ai.StoredCredential{OAuth: &ai.OAuthToken{AccessToken: "a", AccountID: "acc", Expiry: time.Now().Add(time.Hour)}}, nil)
	c, err := (&Source{Store: store, Provider: ai.Provider("chatgpt")}).Credential(context.Background())
	require.NoError(t, err)
	assert.Equal(t, ai.Credential{Provider: "chatgpt", AccessToken: "a", AccountID: "acc"}, c)
}

func TestSourceRefreshesAndSaves(t *testing.T) {
	var form url.Values
	srv := tokenServer(t, &form, `{"access_token":"new","expires_in":3600}`, 200)
	store := aimocks.NewMockCredentialStore(t)
	old := ai.OAuthToken{AccessToken: "old", RefreshToken: "r1", AccountID: "acc", Expiry: time.Now().Add(-time.Hour)}
	store.EXPECT().Get(ai.Provider("chatgpt")).Return(ai.StoredCredential{OAuth: &old}, nil)
	store.EXPECT().Put(ai.Provider("chatgpt"), mock.MatchedBy(func(c ai.StoredCredential) bool {
		return c.OAuth.AccessToken == "new" && c.OAuth.RefreshToken == "r1" && c.OAuth.AccountID == "acc"
	})).Return(nil)

	c, err := (&Source{Store: store, Provider: ai.Provider("chatgpt"), Client: Client{TokenURL: srv.URL}}).Credential(context.Background())
	require.NoError(t, err)
	assert.Equal(t, "new", c.AccessToken)
	assert.Equal(t, ai.Provider("chatgpt"), c.Provider)
	assert.Equal(t, "refresh_token", form.Get("grant_type"))
}

func TestSourceRefreshFailureKeepsStaleToken(t *testing.T) {
	var form url.Values
	srv := tokenServer(t, &form, `{"error":"server_error"}`, 500)
	store := aimocks.NewMockCredentialStore(t)
	store.EXPECT().Get(ai.Provider("chatgpt")).Return(ai.StoredCredential{OAuth: &ai.OAuthToken{AccessToken: "old", RefreshToken: "r", AccountID: "acc", Expiry: time.Now().Add(-time.Hour)}}, nil).Times(2)
	c, err := (&Source{Store: store, Provider: ai.Provider("chatgpt"), Client: Client{TokenURL: srv.URL}, Log: slog.New(slog.NewTextHandler(io.Discard, nil))}).Credential(context.Background())
	require.NoError(t, err)
	assert.Equal(t, ai.Credential{Provider: "chatgpt", AccessToken: "old", AccountID: "acc"}, c)
}

func TestSourceSaveFailureIsReported(t *testing.T) {
	var form url.Values
	srv := tokenServer(t, &form, `{"access_token":"new"}`, 200)
	store := aimocks.NewMockCredentialStore(t)
	store.EXPECT().Get(ai.Provider("chatgpt")).Return(ai.StoredCredential{OAuth: &ai.OAuthToken{AccessToken: "old", RefreshToken: "r", Expiry: time.Now().Add(-time.Hour)}}, nil)
	store.EXPECT().Put(ai.Provider("chatgpt"), mock.Anything).Return(errors.New("disk full"))
	_, err := (&Source{Store: store, Provider: ai.Provider("chatgpt"), Client: Client{TokenURL: srv.URL}}).Credential(context.Background())
	assert.ErrorContains(t, err, "disk full")
}

func TestSourceWithoutLogin(t *testing.T) {
	store := aimocks.NewMockCredentialStore(t)
	store.EXPECT().Get(ai.Provider("chatgpt")).Return(ai.StoredCredential{}, ai.ErrNotLoggedIn)
	_, err := (&Source{Store: store, Provider: ai.Provider("chatgpt")}).Credential(context.Background())
	assert.ErrorIs(t, err, ai.ErrNotLoggedIn)
	assert.ErrorContains(t, err, "run this application login chatgpt")
}

func TestSourceAppNameInHint(t *testing.T) {
	store := aimocks.NewMockCredentialStore(t)
	store.EXPECT().Get(ai.Provider("chatgpt")).Return(ai.StoredCredential{}, ai.ErrNotLoggedIn)
	_, err := (&Source{Store: store, Provider: ai.Provider("chatgpt"), AppName: "myapp"}).Credential(context.Background())
	assert.ErrorContains(t, err, "run myapp login chatgpt")
}

func TestLoggedInIsOffline(t *testing.T) {
	store := aimocks.NewMockCredentialStore(t)
	store.EXPECT().Get(ai.Provider("chatgpt")).Return(ai.StoredCredential{OAuth: &ai.OAuthToken{AccessToken: "a", RefreshToken: "r", Expiry: time.Now().Add(-time.Hour)}}, nil).Once()
	store.EXPECT().Get(ai.Provider("chatgpt")).Return(ai.StoredCredential{}, ai.ErrNotLoggedIn).Once()
	s := &Source{Store: store, Provider: ai.Provider("chatgpt"), Client: Client{TokenURL: "http://127.0.0.1:1/unreachable"}}
	assert.NoError(t, s.LoggedIn(), "an expired token with a refresh token still counts, without a refresh")
	assert.ErrorContains(t, s.LoggedIn(), "run this application login chatgpt")
}

func TestLoggedInExpiredWithoutRefreshToken(t *testing.T) {
	store := aimocks.NewMockCredentialStore(t)
	store.EXPECT().Get(ai.Provider("chatgpt")).Return(ai.StoredCredential{OAuth: &ai.OAuthToken{AccessToken: "a", Expiry: time.Now().Add(-time.Hour)}}, nil)
	s := &Source{Store: store, Provider: ai.Provider("chatgpt"), AppName: "myapp"}
	err := s.LoggedIn()
	assert.ErrorIs(t, err, ai.ErrLoginExpired)
	assert.ErrorContains(t, err, "run myapp login chatgpt")
	_, err = s.Credential(context.Background())
	assert.ErrorIs(t, err, ai.ErrLoginExpired)
}

// Two Sources share one store (two processes, in effect). The first rotates
// the refresh token; the second read the old login before that, so its own
// refresh fails with invalid_grant. It must pick up the rotated token.
func TestSourceUsesTokenRotatedByAnotherSource(t *testing.T) {
	rotated := ai.OAuthToken{AccessToken: "rotated", RefreshToken: "r2", AccountID: "acc", Expiry: time.Now().Add(time.Hour)}
	stale := ai.OAuthToken{AccessToken: "old", RefreshToken: "r1", AccountID: "acc", Expiry: time.Now().Add(-time.Hour)}

	var form url.Values
	srv := tokenServer(t, &form, `{"error":"invalid_grant"}`, 400)
	store := aimocks.NewMockCredentialStore(t)
	store.EXPECT().Get(ai.Provider("chatgpt")).Return(ai.StoredCredential{OAuth: &stale}, nil).Once()
	store.EXPECT().Get(ai.Provider("chatgpt")).Return(ai.StoredCredential{OAuth: &rotated}, nil).Once()

	c, err := (&Source{Store: store, Provider: ai.Provider("chatgpt"), Client: Client{TokenURL: srv.URL}}).Credential(context.Background())
	require.NoError(t, err)
	assert.Equal(t, ai.Credential{Provider: "chatgpt", AccessToken: "rotated", AccountID: "acc"}, c)
	assert.Equal(t, "r1", form.Get("refresh_token"))
}

// An unchanged or still-expired login after a failed refresh is not "newer".
func TestSourceKeepsStaleTokenWhenStoreHoldsNothingNewer(t *testing.T) {
	stale := ai.OAuthToken{AccessToken: "old", RefreshToken: "r1", Expiry: time.Now().Add(-time.Hour)}
	expiredOther := ai.OAuthToken{AccessToken: "other", RefreshToken: "r2", Expiry: time.Now().Add(-time.Minute)}
	for name, again := range map[string]ai.OAuthToken{"same": stale, "also expired": expiredOther} {
		t.Run(name, func(t *testing.T) {
			var form url.Values
			srv := tokenServer(t, &form, `{"error":"invalid_grant"}`, 400)
			store := aimocks.NewMockCredentialStore(t)
			store.EXPECT().Get(ai.Provider("chatgpt")).Return(ai.StoredCredential{OAuth: &stale}, nil).Once()
			store.EXPECT().Get(ai.Provider("chatgpt")).Return(ai.StoredCredential{OAuth: &again}, nil).Once()
			c, err := (&Source{Store: store, Provider: ai.Provider("chatgpt"), Client: Client{TokenURL: srv.URL}, Log: slog.New(slog.NewTextHandler(io.Discard, nil))}).Credential(context.Background())
			require.NoError(t, err)
			assert.Equal(t, "old", c.AccessToken)
		})
	}
}

func TestSourceCancelledRefreshReturnsContextError(t *testing.T) {
	release := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { <-release }))
	defer srv.Close()
	defer close(release)
	store := aimocks.NewMockCredentialStore(t)
	store.EXPECT().Get(ai.Provider("chatgpt")).Return(ai.StoredCredential{OAuth: &ai.OAuthToken{AccessToken: "old", RefreshToken: "r", Expiry: time.Now().Add(-time.Hour)}}, nil)

	var logs bytes.Buffer
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err := (&Source{Store: store, Provider: ai.Provider("chatgpt"), Client: Client{TokenURL: srv.URL}, Log: slog.New(slog.NewTextHandler(&logs, nil))}).Credential(ctx)
	assert.ErrorIs(t, err, context.Canceled)
	assert.NotContains(t, logs.String(), "refresh failed", "a cancelled caller is not a provider failure")
	assert.Empty(t, logs.String())
}

// N goroutines share one Source over a real store: one token request.
func TestSourceConcurrentCallersRefreshOnce(t *testing.T) {
	var requests atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		_, _ = io.WriteString(w, `{"access_token":"fresh","refresh_token":"r2","expires_in":3600}`)
	}))
	defer srv.Close()
	store := filestore.New(filepath.Join(t.TempDir(), "auth.json"))
	require.NoError(t, store.Put(ai.ChatGPT, ai.StoredCredential{OAuth: &ai.OAuthToken{AccessToken: "old", RefreshToken: "r1", Expiry: time.Now().Add(-time.Hour)}}))
	src := &Source{Store: store, Provider: ai.ChatGPT, Client: Client{TokenURL: srv.URL}}

	const n = 20
	var wg sync.WaitGroup
	got := make([]string, n)
	errs := make([]error, n)
	for i := range n {
		wg.Add(1)
		go func() {
			defer wg.Done()
			c, err := src.Credential(context.Background())
			got[i], errs[i] = c.AccessToken, err
		}()
	}
	wg.Wait()
	for i := range n {
		require.NoError(t, errs[i])
		assert.Equal(t, "fresh", got[i])
	}
	assert.EqualValues(t, 1, requests.Load())
}
