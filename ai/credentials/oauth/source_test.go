// Moved from nefervox (bnema.dev/nefervox), relicensed MIT by its owner.

package oauth

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"
	"time"

	"bnema.dev/libnefer/ai"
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
	assert.Equal(t, ai.Credential{AccessToken: "a", AccountID: "acc"}, c)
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
	assert.Equal(t, "refresh_token", form.Get("grant_type"))
}

func TestSourceRefreshFailureKeepsStaleToken(t *testing.T) {
	var form url.Values
	srv := tokenServer(t, &form, `{"error":"server_error"}`, 500)
	store := aimocks.NewMockCredentialStore(t)
	store.EXPECT().Get(ai.Provider("chatgpt")).Return(ai.StoredCredential{OAuth: &ai.OAuthToken{AccessToken: "old", RefreshToken: "r", AccountID: "acc", Expiry: time.Now().Add(-time.Hour)}}, nil)
	c, err := (&Source{Store: store, Provider: ai.Provider("chatgpt"), Client: Client{TokenURL: srv.URL}}).Credential(context.Background())
	require.NoError(t, err)
	assert.Equal(t, ai.Credential{AccessToken: "old", AccountID: "acc"}, c)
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
	store.EXPECT().Get(ai.Provider("chatgpt")).Return(ai.StoredCredential{OAuth: &ai.OAuthToken{AccessToken: "a", Expiry: time.Now().Add(-time.Hour)}}, nil).Once()
	store.EXPECT().Get(ai.Provider("chatgpt")).Return(ai.StoredCredential{}, ai.ErrNotLoggedIn).Once()
	s := &Source{Store: store, Provider: ai.Provider("chatgpt"), Client: Client{TokenURL: "http://127.0.0.1:1/unreachable"}}
	assert.NoError(t, s.LoggedIn(), "an expired token still counts, without a refresh")
	assert.ErrorContains(t, s.LoggedIn(), "run this application login chatgpt")
}
