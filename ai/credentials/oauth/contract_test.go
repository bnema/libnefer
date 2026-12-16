package oauth

import (
	"bytes"
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"

	"bnema.dev/libnefer/ai"
	aimocks "bnema.dev/libnefer/ai/internal/mocks/ai"
)

const (
	secretAccess  = "SECRET-ACCESS-TOKEN"
	secretRefresh = "SECRET-REFRESH-TOKEN"
)

func expiredLogin() ai.StoredCredential {
	return ai.StoredCredential{OAuth: &ai.OAuthToken{
		AccessToken: secretAccess, RefreshToken: secretRefresh, AccountID: "acc",
		Expiry: time.Now().Add(-time.Hour),
	}}
}

func TestContractExpiredTokenRefreshedAndSavedOnce(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		_, _ = io.WriteString(w, `{"access_token":"fresh","refresh_token":"rotated","expires_in":3600}`)
	}))
	defer srv.Close()

	store := aimocks.NewMockCredentialStore(t)
	store.EXPECT().Get(ai.Provider("claude")).Return(expiredLogin(), nil).Once()
	store.EXPECT().Put(ai.Provider("claude"), mock.MatchedBy(func(c ai.StoredCredential) bool {
		return c.OAuth != nil && c.OAuth.AccessToken == "fresh" && c.OAuth.RefreshToken == "rotated" && c.OAuth.AccountID == "acc"
	})).Return(nil).Once()

	src := &Source{Store: store, Provider: "claude", Client: Client{TokenURL: srv.URL}}
	c, err := src.Credential(context.Background())
	require.NoError(t, err)
	assert.Equal(t, "fresh", c.AccessToken)
	assert.EqualValues(t, 1, calls.Load())
}

func TestContractRefreshFailureReturnsStaleTokenAndLogsNoSecrets(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, `{"error":"boom","echo":"`+secretRefresh+`"}`, http.StatusInternalServerError)
	}))
	defer srv.Close()

	var logs bytes.Buffer
	store := aimocks.NewMockCredentialStore(t)
	store.EXPECT().Get(ai.Provider("claude")).Return(expiredLogin(), nil).Times(2) // read, then re-read after the failed refresh
	src := &Source{
		Store: store, Provider: "claude", Client: Client{TokenURL: srv.URL},
		Log: slog.New(slog.NewJSONHandler(&logs, nil)),
	}
	c, err := src.Credential(context.Background())
	require.NoError(t, err)
	assert.Equal(t, secretAccess, c.AccessToken, "stale token is returned")

	out := logs.String()
	assert.Contains(t, out, "refresh failed")
	assert.NotContains(t, out, secretAccess)
	assert.NotContains(t, out, secretRefresh)
}

func TestContractNoStoredLogin(t *testing.T) {
	store := aimocks.NewMockCredentialStore(t)
	store.EXPECT().Get(ai.Provider("claude")).Return(ai.StoredCredential{}, ai.ErrNotLoggedIn).Once()
	_, err := (&Source{Store: store, Provider: "claude"}).Credential(context.Background())
	assert.ErrorIs(t, err, ai.ErrNotLoggedIn)
}

func TestContractExpiredWithoutRefreshToken(t *testing.T) {
	store := aimocks.NewMockCredentialStore(t)
	store.EXPECT().Get(ai.Provider("claude")).Return(ai.StoredCredential{OAuth: &ai.OAuthToken{
		AccessToken: secretAccess, Expiry: time.Now().Add(-time.Hour),
	}}, nil).Once()
	_, err := (&Source{Store: store, Provider: "claude"}).Credential(context.Background())
	require.ErrorIs(t, err, ai.ErrLoginExpired)
	assert.NotContains(t, err.Error(), secretAccess)
}

func TestContractRefreshErrorBodyEchoingTokenIsNotLeaked(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = r.ParseForm()
		w.WriteHeader(http.StatusBadRequest)
		_, _ = io.WriteString(w, `{"error":"invalid_grant","refresh_token":"`+r.PostForm.Get("refresh_token")+`"}`)
	}))
	defer srv.Close()

	_, err := Client{TokenURL: srv.URL}.Refresh(context.Background(), ai.OAuthToken{AccessToken: secretAccess, RefreshToken: secretRefresh})
	require.Error(t, err)
	assert.NotContains(t, err.Error(), secretRefresh)
	assert.NotContains(t, err.Error(), secretAccess)
	assert.Contains(t, err.Error(), "400")

	// Same through the source, with JSON bodies and the logger.
	var logs bytes.Buffer
	store := aimocks.NewMockCredentialStore(t)
	store.EXPECT().Get(ai.Provider("claude")).Return(expiredLogin(), nil).Times(2) // read, then re-read after the failed refresh
	src := &Source{Store: store, Provider: "claude", Client: Client{TokenURL: srv.URL}, Log: slog.New(slog.NewTextHandler(&logs, nil))}
	_, err = src.Credential(context.Background())
	require.NoError(t, err)
	assert.NotContains(t, logs.String(), secretRefresh)
	assert.NotContains(t, logs.String(), secretAccess)
}
