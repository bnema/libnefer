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

// LoggedIn reports, without network, whether a login is stored.
func (s *Source) LoggedIn() error {
	c, err := s.Store.Get(s.Provider)
	if errors.Is(err, ai.ErrNotLoggedIn) || err == nil && c.OAuth == nil {
		return s.notLoggedIn()
	}
	return err
}

// Credential returns a usable token.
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
	if tok.Expired(s.Client.now()) && tok.RefreshToken == "" {
		return ai.Credential{}, fmt.Errorf("%w: no refresh token", ai.ErrLoginExpired)
	}
	if tok.Expired(s.Client.now()) {
		next, err := s.Client.Refresh(ctx, tok)
		if err != nil {
			s.log().Warn("token refresh failed, using the stale token", "provider", string(s.Provider), "error", err.Error())
			// The stale token gets a 401, which asks for a new login.
			return ai.Credential{AccessToken: tok.AccessToken, AccountID: tok.AccountID}, nil
		}
		// Providers may rotate refresh tokens: an unsaved one ends the login.
		if err := s.Store.Put(s.Provider, ai.StoredCredential{OAuth: &next}); err != nil {
			return ai.Credential{}, fmt.Errorf("save refreshed token: %w", err)
		}
		tok = next
	}
	return ai.Credential{AccessToken: tok.AccessToken, AccountID: tok.AccountID}, nil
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
