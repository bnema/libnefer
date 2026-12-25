// Moved from nefervox (bnema.dev/nefervox), relicensed MIT by its owner.

package oauth

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sync"

	"bnema.dev/libnefer/ai"
)

// Source implements ai.CredentialSource from the stored login,
// refreshing and saving it when expired.
type Source struct {
	Store    ai.CredentialStore
	Provider ai.Provider
	Client   Client
	// AppName names the application in the login hint; empty means DefaultAppName.
	AppName string
	// Log receives refresh failures (never secrets); nil means slog.Default.
	Log *slog.Logger
	mu  sync.Mutex
}

var _ ai.CredentialSource = (*Source)(nil)

// LoggedIn reports, without network, whether a usable login is stored. An
// expired token with a refresh token still counts: Credential can renew it.
// An expired token without one returns ai.ErrLoginExpired.
func (s *Source) LoggedIn() error {
	c, err := s.Store.Get(s.Provider)
	if errors.Is(err, ai.ErrNotLoggedIn) || err == nil && c.OAuth == nil {
		return s.notLoggedIn()
	}
	if err != nil {
		return err
	}
	if c.OAuth.Expired(s.Client.now()) && c.OAuth.RefreshToken == "" {
		return s.expired()
	}
	return nil
}

// Credential returns a usable token. Share one Source per provider and store:
// it serializes refreshes, so concurrent callers cause one token request.
// Several Sources over the same store are safe too: when a refresh fails
// because another one already rotated the refresh token, the newer saved token
// is used. If ctx ends during the refresh, its error is returned. Any other
// refresh failure is logged and returns the stale token, so the provider then
// yields ai.ErrLoginExpired: retry once on it before asking the user to log in
// again.
func (s *Source) Credential(ctx context.Context) (ai.Credential, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	c, err := s.Store.Get(s.Provider)
	if errors.Is(err, ai.ErrNotLoggedIn) || err == nil && c.OAuth == nil {
		return ai.Credential{}, s.notLoggedIn()
	}
	if err != nil {
		return ai.Credential{}, err
	}
	tok := *c.OAuth
	if !tok.Expired(s.Client.now()) {
		return s.credential(tok), nil
	}
	if tok.RefreshToken == "" {
		return ai.Credential{}, s.expired()
	}
	next, err := s.Client.Refresh(ctx, tok)
	if err != nil {
		if ctx.Err() != nil {
			// Not a provider failure: the caller gave up.
			return ai.Credential{}, fmt.Errorf("refresh token: %w", ctx.Err())
		}
		// Another process or Source may have rotated the refresh token first,
		// which makes ours invalid. Use what it saved.
		if again, gerr := s.Store.Get(s.Provider); gerr == nil && again.OAuth != nil &&
			again.OAuth.AccessToken != tok.AccessToken && !again.OAuth.Expired(s.Client.now()) {
			return s.credential(*again.OAuth), nil
		}
		s.log().Warn("token refresh failed, using the stale token", "provider", string(s.Provider), "error", err.Error())
		// The stale token gets a 401, which asks for a new login.
		return s.credential(tok), nil
	}
	// Providers may rotate refresh tokens: an unsaved one ends the login.
	if err := s.Store.Put(s.Provider, ai.StoredCredential{OAuth: &next}); err != nil {
		return ai.Credential{}, fmt.Errorf("save refreshed token: %w", err)
	}
	return s.credential(next), nil
}

func (s *Source) credential(t ai.OAuthToken) ai.Credential {
	return ai.Credential{Provider: s.Provider, AccessToken: t.AccessToken, AccountID: t.AccountID}
}

func (s *Source) expired() error {
	return fmt.Errorf("%w: no refresh token, run %s login %s", ai.ErrLoginExpired, appName(s.AppName), s.Provider)
}

func (s *Source) log() *slog.Logger {
	if s.Log != nil {
		return s.Log
	}
	return slog.Default()
}

func (s *Source) notLoggedIn() error {
	return fmt.Errorf("%w: run %s login %s", ai.ErrNotLoggedIn, appName(s.AppName), s.Provider)
}

// DefaultAppName is used in user-facing text when AppName is empty.
const DefaultAppName = "this application"

func appName(n string) string {
	if n == "" {
		return DefaultAppName
	}
	return n
}
