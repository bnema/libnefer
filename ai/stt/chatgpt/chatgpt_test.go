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
