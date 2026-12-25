// Partly moved from nefervox (bnema.dev/nefervox), relicensed MIT by its owner:
// the credential and transcription ports.

package ai

import (
	"context"
	"io"
)

// CredentialSource supplies a fresh credential, refreshing it when needed.
// It returns ErrNotLoggedIn or ErrLoginExpired when no usable login exists.
type CredentialSource interface {
	Credential(ctx context.Context) (Credential, error)
}

// CredentialStore persists provider logins. Get returns ErrNotLoggedIn when
// the provider has none.
type CredentialStore interface {
	Get(provider Provider) (StoredCredential, error)
	Put(provider Provider, c StoredCredential) error
	Delete(provider Provider) error
}

// Authenticator runs a provider's interactive login and stores the result.
type Authenticator interface {
	Login(ctx context.Context) error
}

// Transcriber turns a whole audio clip into text.
type Transcriber interface {
	Transcribe(ctx context.Context, audio Audio, language string) (string, error)
}

// StreamTranscriber transcribes raw audio while it is captured. update gets
// the whole text so far, called from one goroutine, in order; text before a
// server endpoint never changes.
type StreamTranscriber interface {
	Stream(ctx context.Context, pcm io.Reader, language string, update func(text string)) (string, error)
}

// Chat streams a model response. The channel is closed after a final Done
// event; cancelling ctx ends the stream with Done{Err: ctx.Err()}. Read the
// channel until it closes or cancel ctx: otherwise the stream blocks. A
// malformed or incomplete stream ends with Done.Err set, never as a success.
type Chat interface {
	Stream(ctx context.Context, req ChatRequest) (<-chan Event, error)
}
