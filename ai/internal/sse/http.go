package sse

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
)

// ErrBaseURL reports an unusable base URL. It never includes the URL, which
// may carry credentials.
var ErrBaseURL = errors.New("invalid base URL")

// ValidateBase checks that base is an absolute http(s) URL with a host.
func ValidateBase(base string) error {
	u, err := url.Parse(base)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return ErrBaseURL
	}
	return nil
}

// Client returns c prepared for credentialed requests: a shallow copy that
// never follows redirects, so a redirect cannot carry the Authorization header
// to another host. A nil c yields a fresh client with the same rule. The
// caller's client is not modified.
func Client(c *http.Client) *http.Client {
	var cp http.Client
	if c != nil {
		cp = *c
	}
	cp.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	return &cp
}

// TransportError strips the request URL that net/http wraps around transport
// errors. The underlying cause is kept, so errors.Is still matches
// context.Canceled and context.DeadlineExceeded.
func TransportError(err error) error {
	var ue *url.Error
	if errors.As(err, &ue) && ue.Err != nil {
		return ue.Err
	}
	return err
}

// ErrorCode reads the provider's error code or type, never its message, from
// a non-success response body. Values that are not plain identifiers are
// dropped.
func ErrorCode(r io.Reader) string {
	var b struct {
		Code  string `json:"code"`
		Error struct {
			Code string `json:"code"`
			Type string `json:"type"`
		} `json:"error"`
	}
	_ = json.NewDecoder(io.LimitReader(r, 64<<10)).Decode(&b)
	for _, c := range []string{b.Error.Code, b.Error.Type, b.Code} {
		if s := SafeCode(c); s != "" {
			return s
		}
	}
	return ""
}
