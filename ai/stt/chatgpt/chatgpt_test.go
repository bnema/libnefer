// Moved from nefervox (bnema.dev/nefervox), relicensed MIT by its owner.

package chatgpt

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"

	"bnema.dev/libnefer/ai"
	aimocks "bnema.dev/libnefer/ai/internal/mocks/ai"
)

var audio = ai.Audio{Data: []byte("RIFF"), Filename: "a.wav", MIMEType: "audio/wav"}

func TestTranscribe(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, "/backend-api/transcribe", r.URL.Path)
		assert.Equal(t, "Bearer tok", r.Header.Get("Authorization"))
		assert.Equal(t, "acc", r.Header.Get("ChatGPT-Account-Id"))
		if !assert.NoError(t, r.ParseMultipartForm(1<<20)) {
			return
		}
		assert.Equal(t, "fr", r.FormValue("language"))
		f, fh, err := r.FormFile("file")
		if !assert.NoError(t, err) {
			return
		}
		assert.Equal(t, "audio/wav", fh.Header.Get("Content-Type"))
		b, _ := io.ReadAll(f)
		assert.Equal(t, "RIFF", string(b))
		_, _ = io.WriteString(w, `{"text":" Bonjour. "}`)
	}))
	defer srv.Close()
	creds := aimocks.NewMockCredentialSource(t)
	creds.EXPECT().Credential(mock.Anything).Return(ai.Credential{AccessToken: "tok", AccountID: "acc"}, nil)

	text, err := (&Transcriber{Credentials: creds, BaseURL: srv.URL + "/backend-api"}).Transcribe(context.Background(), audio, "fr")
	require.NoError(t, err)
	assert.Equal(t, "Bonjour.", text)
}

func TestUnauthorized(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(401) }))
	defer srv.Close()
	creds := aimocks.NewMockCredentialSource(t)
	creds.EXPECT().Credential(mock.Anything).Return(ai.Credential{AccessToken: "tok"}, nil)

	_, err := (&Transcriber{Credentials: creds, BaseURL: srv.URL}).Transcribe(context.Background(), audio, "")
	assert.ErrorIs(t, err, ai.ErrLoginExpired)
}

// Statuses map to ai errors and the error text never holds the token, even
// when the server echoes it back in the body.
func TestTranscribeErrorsHoldNoToken(t *testing.T) {
	const token = "SECRET-TOKEN-123"
	for _, tc := range []struct {
		status  int
		expired bool
	}{{401, true}, {403, true}, {500, false}, {429, false}} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(tc.status)
			_, _ = io.WriteString(w, `{"error":"bad","echo":"`+r.Header.Get("Authorization")+`"}`)
		}))
		creds := aimocks.NewMockCredentialSource(t)
		creds.EXPECT().Credential(mock.Anything).Return(ai.Credential{AccessToken: token, AccountID: "acc"}, nil)

		_, err := (&Transcriber{Credentials: creds, BaseURL: srv.URL}).Transcribe(context.Background(), audio, "")
		srv.Close()
		require.Error(t, err)
		assert.Equal(t, tc.expired, errors.Is(err, ai.ErrLoginExpired), "status %d", tc.status)
		assert.NotContains(t, err.Error(), token)
		assert.Contains(t, err.Error(), strconv.Itoa(tc.status))
		if !tc.expired {
			var he *ai.HTTPError
			require.ErrorAs(t, err, &he)
			assert.Equal(t, tc.status, he.Status)
			assert.Empty(t, he.Code, "no body, so no provider code")
		}
	}
}

// A redirect would carry the account ID, and on a subdomain the token, to
// another host.
func TestRedirectsAreNotFollowed(t *testing.T) {
	var leaked atomic.Bool
	other := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { leaked.Store(true) }))
	defer other.Close()
	first := httptest.NewServer(http.RedirectHandler(other.URL, http.StatusTemporaryRedirect))
	defer first.Close()

	calls := map[string]func(*Transcriber) (string, error){
		"transcribe": func(tr *Transcriber) (string, error) { return tr.Transcribe(t.Context(), audio, "") },
		"stream": func(tr *Transcriber) (string, error) {
			return tr.Stream(t.Context(), bytes.NewReader(nil), "", nil)
		},
	}
	for name, call := range calls {
		for kind, client := range map[string]*http.Client{"default": nil, "injected": {}} {
			t.Run(name+"/"+kind, func(t *testing.T) {
				creds := aimocks.NewMockCredentialSource(t)
				creds.EXPECT().Credential(mock.Anything).Return(ai.Credential{AccessToken: "tok", AccountID: "acc"}, nil)
				_, err := call(&Transcriber{Credentials: creds, BaseURL: first.URL, RealtimeURL: first.URL, Client: client})
				var he *ai.HTTPError
				require.ErrorAs(t, err, &he)
				assert.Equal(t, http.StatusTemporaryRedirect, he.Status)
				assert.False(t, leaked.Load(), "the redirect target must never be contacted")
				if client != nil {
					assert.Nil(t, client.CheckRedirect, "the caller's client must not change")
				}
			})
		}
	}
}

func TestTransportErrorsHoldNoURL(t *testing.T) {
	srv := httptest.NewServer(http.NotFoundHandler())
	srv.Close() // refuses connections
	for _, base := range []string{srv.URL + "/private-path", "http://user:private-path@host:bad port/"} {
		creds := aimocks.NewMockCredentialSource(t)
		creds.EXPECT().Credential(mock.Anything).Return(ai.Credential{AccessToken: "tok"}, nil)
		tr := &Transcriber{Credentials: creds, BaseURL: base, RealtimeURL: base}

		_, err := tr.Transcribe(t.Context(), audio, "")
		require.Error(t, err)
		assert.NotContains(t, err.Error(), "private-path")
		_, err = tr.Stream(t.Context(), bytes.NewReader(nil), "", nil)
		require.Error(t, err)
		assert.NotContains(t, err.Error(), "private-path")
	}
}

func TestStreamUnauthorizedHoldsNoToken(t *testing.T) {
	const token = "SECRET-TOKEN-123"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "echo "+r.Header.Get("Authorization"), http.StatusUnauthorized)
	}))
	defer srv.Close()
	creds := aimocks.NewMockCredentialSource(t)
	creds.EXPECT().Credential(mock.Anything).Return(ai.Credential{AccessToken: token}, nil)
	tr := &Transcriber{Credentials: creds, RealtimeURL: "ws" + strings.TrimPrefix(srv.URL, "http")}
	_, err := tr.Stream(streamTestContext(t), bytes.NewReader(nil), "", nil)
	require.ErrorIs(t, err, ai.ErrLoginExpired)
	assert.NotContains(t, err.Error(), token)
}
