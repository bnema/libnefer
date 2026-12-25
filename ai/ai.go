// Partly moved from nefervox (bnema.dev/nefervox), relicensed MIT by its owner:
// the credential types and their auth.json format.

// Package ai is the provider-neutral domain for subscription-based AI
// providers: identities, capabilities, errors and redacted credentials.
package ai

import (
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strconv"
	"time"
)

// Provider identifies a subscription provider.
type Provider string

// Known providers.
const (
	ChatGPT Provider = "chatgpt"
	Claude  Provider = "claude"
)

// Capability is a feature a provider may offer.
type Capability string

// Known capabilities.
const (
	Transcribe       Capability = "transcribe"
	TranscribeStream Capability = "transcribe-stream"
	Images           Capability = "images"
	Tools            Capability = "tools"
)

// Support is the state of one matrix cell. The zero value is Unknown.
type Support int

// Support values.
const (
	// Unknown means support is unverified: callers may try, without guarantee.
	Unknown Support = iota
	// Yes means the capability is known to work.
	Yes
	// No means the capability is known not to exist.
	No
)

func (s Support) String() string {
	switch s {
	case Yes:
		return "yes"
	case No:
		return "no"
	default:
		return "unknown"
	}
}

// Matrix maps providers to their per-capability support. Missing cells are Unknown.
type Matrix map[Provider]map[Capability]Support

// Support returns the cell for p and c, or Unknown when absent.
func (m Matrix) Support(p Provider, c Capability) Support {
	return m[p][c]
}

// Require returns an *UnsupportedError when the cell is No. Yes and Unknown pass.
func (m Matrix) Require(p Provider, c Capability) error {
	if m.Support(p, c) == No {
		return &UnsupportedError{Provider: p, Capability: c}
	}
	return nil
}

// DefaultMatrix is the capability matrix of the built-in providers. Its cells
// rest on tests against local fakes, not on live calls; in particular, whether
// ChatGPT Realtime (TranscribeStream) accepts a subscription token is
// unverified.
var DefaultMatrix = Matrix{
	ChatGPT: {Transcribe: Yes, TranscribeStream: Yes, Images: Yes, Tools: Yes},
	Claude:  {Transcribe: Yes, TranscribeStream: Yes, Images: Yes, Tools: Yes},
}

// Require checks DefaultMatrix; see Matrix.Require.
func Require(p Provider, c Capability) error { return DefaultMatrix.Require(p, c) }

// Sentinel errors.
var (
	ErrUnsupported = errors.New("ai: capability not supported")
	ErrNotLoggedIn = errors.New("ai: not logged in")
	// ErrLoginExpired reports a rejected or unrenewable login: HTTP 401, and
	// also 403 in transcription. Retry once before asking the user to log in.
	ErrLoginExpired = errors.New("ai: login expired, log in again")
	// ErrIncomplete reports a reply the model did not finish (a token limit,
	// a paused turn or an exceeded context window).
	ErrIncomplete = errors.New("ai: response incomplete")
)

// UnsupportedError reports a capability a provider is known not to offer.
type UnsupportedError struct {
	Provider   Provider
	Capability Capability
}

func (e *UnsupportedError) Error() string {
	return fmt.Sprintf("ai: provider %q does not support %q", string(e.Provider), string(e.Capability))
}

// Is makes errors.Is(err, ErrUnsupported) true.
func (e *UnsupportedError) Is(target error) bool { return target == ErrUnsupported }

// HTTPError is a non-success HTTP response. It carries only the status and the
// provider's error code; bodies are never included. Code is empty for
// transcription failures and when the provider's code is not a plain
// identifier.
type HTTPError struct {
	Status int
	Code   string
}

func (e *HTTPError) Error() string {
	if e.Code == "" {
		return "ai: http status " + strconv.Itoa(e.Status)
	}
	return "ai: http status " + strconv.Itoa(e.Status) + ": " + e.Code
}

// StreamError is a failure the provider reported in the middle of a chat
// stream. Code is the provider's error code when it is a plain identifier,
// otherwise empty; provider text is never included.
type StreamError struct {
	Code string
}

func (e *StreamError) Error() string {
	if e.Code == "" {
		return "ai: stream error"
	}
	return "ai: stream error: " + e.Code
}

const (
	// SampleRate is the PCM capture sample rate in Hz (s16le mono).
	SampleRate = 24000
	// BytesPerSecond is the PCM byte rate (two bytes per sample).
	BytesPerSecond = SampleRate * 2
)

// Audio is audio to transcribe.
type Audio struct {
	Data     []byte
	Filename string
	MIMEType string
	Duration time.Duration
}

const redacted = "[redacted]"

// Credential is a ready-to-use secret for one provider. It never prints its
// secrets, except that fmt cannot redact a value held in an unexported field of
// your own type.
type Credential struct {
	Provider    Provider
	AccessToken string
	AccountID   string
}

func (Credential) String() string               { return redacted }
func (Credential) GoString() string             { return redacted }
func (Credential) LogValue() slog.Value         { return slog.StringValue(redacted) }
func (c Credential) Format(f fmt.State, _ rune) { _, _ = f.Write([]byte(redacted)) }

// MarshalJSON redacts the credential, so a Credential nested in a logged or
// serialized struct never leaks.
func (Credential) MarshalJSON() ([]byte, error) { return json.Marshal(redacted) }

// OAuthToken is a stored OAuth 2 token set. It never prints its secrets.
// The JSON tags are the on-disk auth.json format shared with nefervox; JSON
// encoding holds the secrets in clear.
type OAuthToken struct {
	AccessToken  string    `json:"access_token"`
	RefreshToken string    `json:"refresh_token,omitempty"`
	Expiry       time.Time `json:"expiry,omitzero"`
	IDToken      string    `json:"id_token,omitempty"`
	AccountID    string    `json:"account_id,omitempty"`
}

// Expired reports whether the token is past expiry, with a one minute
// margin. A zero expiry never expires.
func (t OAuthToken) Expired(now time.Time) bool {
	return !t.Expiry.IsZero() && now.After(t.Expiry.Add(-time.Minute))
}

func (OAuthToken) String() string               { return redacted }
func (OAuthToken) GoString() string             { return redacted }
func (OAuthToken) LogValue() slog.Value         { return slog.StringValue(redacted) }
func (t OAuthToken) Format(f fmt.State, _ rune) { _, _ = f.Write([]byte(redacted)) }

// StoredCredential is what a login saves for one provider: an API key or an
// OAuth token. It never prints its secrets. The JSON tags are the on-disk
// auth.json format shared with nefervox; JSON encoding holds the secrets in
// clear.
type StoredCredential struct {
	APIKey string      `json:"api_key,omitempty"`
	OAuth  *OAuthToken `json:"oauth,omitempty"`
}

func (StoredCredential) String() string               { return redacted }
func (StoredCredential) GoString() string             { return redacted }
func (StoredCredential) LogValue() slog.Value         { return slog.StringValue(redacted) }
func (c StoredCredential) Format(f fmt.State, _ rune) { _, _ = f.Write([]byte(redacted)) }
