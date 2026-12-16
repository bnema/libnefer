package ai_test

import (
	"bytes"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"testing"
	"time"

	"bnema.dev/libnefer/ai"
)

func TestRequire(t *testing.T) {
	m := ai.Matrix{ai.ChatGPT: {ai.Images: ai.No, ai.Tools: ai.Yes}}

	err := m.Require(ai.ChatGPT, ai.Images)
	if !errors.Is(err, ai.ErrUnsupported) {
		t.Fatalf("No cell: got %v, want ErrUnsupported", err)
	}
	var ue *ai.UnsupportedError
	if !errors.As(err, &ue) || ue.Provider != ai.ChatGPT || ue.Capability != ai.Images {
		t.Fatalf("bad UnsupportedError: %#v", err)
	}
	if msg := err.Error(); !strings.Contains(msg, "chatgpt") || !strings.Contains(msg, "images") {
		t.Fatalf("message %q must name provider and capability", msg)
	}
	if err := m.Require(ai.ChatGPT, ai.Tools); err != nil {
		t.Fatalf("Yes cell: %v", err)
	}
	if err := m.Require(ai.ChatGPT, ai.Transcribe); err != nil {
		t.Fatalf("Unknown cell: %v", err)
	}
	if err := m.Require(ai.Claude, ai.Images); err != nil {
		t.Fatalf("unknown provider: %v", err)
	}
	if got := m.Support(ai.Claude, ai.Images); got != ai.Unknown {
		t.Fatalf("got %v", got)
	}
	if err := ai.Require(ai.Claude, ai.TranscribeStream); err != nil {
		t.Fatalf("default matrix: %v", err)
	}
}

func TestCredentialsRedacted(t *testing.T) {
	const a, r, acc = "SENTINEL-ACCESS", "SENTINEL-REFRESH", "SENTINEL-ACCOUNT"
	vals := map[string]any{
		"cred":      ai.Credential{Provider: ai.Claude, AccessToken: a, AccountID: acc},
		"credPtr":   &ai.Credential{Provider: ai.Claude, AccessToken: a, AccountID: acc},
		"stored":    ai.StoredCredential{APIKey: "SENTINEL-KEY", OAuth: &ai.OAuthToken{AccessToken: a, RefreshToken: r, AccountID: acc, IDToken: "SENTINEL-ID", Expiry: time.Now()}},
		"storedPtr": &ai.StoredCredential{OAuth: &ai.OAuthToken{AccessToken: a, RefreshToken: r, AccountID: acc}},
		"token":     ai.OAuthToken{AccessToken: a, RefreshToken: r, AccountID: acc},
		"tokenPtr":  &ai.OAuthToken{AccessToken: a, RefreshToken: r, AccountID: acc},
	}
	for name, v := range vals {
		t.Run(name, func(t *testing.T) {
			out := fmt.Sprintf("%v %+v %#v %s %d", v, v, v, v, v)
			var buf bytes.Buffer
			slog.New(slog.NewJSONHandler(&buf, nil)).Info("x", "c", v, slog.Any("d", v))
			slog.New(slog.NewTextHandler(&buf, nil)).Info("x", "c", v)
			out += buf.String()
			for _, s := range []string{a, r, acc, "SENTINEL-KEY", "SENTINEL-ID"} {
				if strings.Contains(out, s) {
					t.Fatalf("leaked %q in %q", s, out)
				}
			}
			if !strings.Contains(out, "[redacted]") {
				t.Fatalf("no redaction marker in %q", out)
			}
		})
	}
}

func TestHTTPErrorNoBody(t *testing.T) {
	if got := (&ai.HTTPError{Status: 429, Code: "rate_limited"}).Error(); !strings.Contains(got, "429") {
		t.Fatal(got)
	}
}
