// Package keycheck asks a provider whether an API key works before the gateway
// saves it (Phase 5 step 4).
//
// The test call lists the provider's models. It needs a valid key, sends no
// prompt and is not billed. It does not prove the account has credit or quota
// left: a key on an account with no credit passes here and fails later, at the
// first plan, with the provider's reason on the failed section.
//
// Only the HTTP status is used. A provider's error text is never passed on or
// logged: OpenAI's, for one, repeats part of the key.
package keycheck

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"time"
)

var (
	// ErrRejected: the provider answered that the key is not valid (or lacks
	// access to the model API).
	ErrRejected = errors.New("key rejected by the provider")
	// ErrBusy: the provider answered 429. The key may be fine; it is not saved
	// because it was not checked.
	ErrBusy = errors.New("provider is limiting requests")
	// ErrUnreachable: no usable answer (network error, timeout, 5xx or an
	// unexpected status). The key is not saved.
	ErrUnreachable = errors.New("provider could not be reached")
	// ErrUnknownProvider: no test call is defined for the provider.
	ErrUnknownProvider = errors.New("no key check for this provider")
)

// Default endpoints. Each is the provider's model list, asked for one model.
var DefaultBaseURLs = map[string]string{
	"gemini":    "https://generativelanguage.googleapis.com",
	"openai":    "https://api.openai.com",
	"anthropic": "https://api.anthropic.com",
}

// Checker makes the test call. BaseURLs replaces the provider addresses (tests
// point them at an httptest server).
type Checker struct {
	BaseURLs map[string]string
	Client   *http.Client
}

// New returns a Checker for the real providers with a 10-second limit per call.
func New() *Checker {
	return &Checker{BaseURLs: DefaultBaseURLs, Client: &http.Client{Timeout: 10 * time.Second}}
}

// Check asks the provider whether key works. nil means it does.
func (c *Checker) Check(ctx context.Context, provider, key string) error {
	base, ok := c.BaseURLs[provider]
	if !ok {
		return ErrUnknownProvider
	}
	var path string
	header := http.Header{}
	switch provider {
	case "gemini":
		// The key goes in a header, not in "?key=": an error from net/http
		// quotes the URL, and the key must never reach a log or a response.
		path = "/v1beta/models?pageSize=1"
		header.Set("x-goog-api-key", key)
	case "openai":
		path = "/v1/models"
		header.Set("Authorization", "Bearer "+key)
	case "anthropic":
		path = "/v1/models?limit=1"
		header.Set("x-api-key", key)
		header.Set("anthropic-version", "2023-06-01")
	default:
		return ErrUnknownProvider
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, base+path, nil)
	if err != nil {
		return fmt.Errorf("%w: %v", ErrUnreachable, err)
	}
	req.Header = header
	res, err := c.Client.Do(req)
	if err != nil {
		// The URL in this error has no key in it (see above).
		return fmt.Errorf("%w: %v", ErrUnreachable, err)
	}
	defer res.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(res.Body, 64<<10))

	switch {
	case res.StatusCode == http.StatusOK:
		return nil
	// Gemini answers a bad key with 400 API_KEY_INVALID; the others with 401.
	// 403 is a key without access to the API (Gemini: API not enabled).
	case res.StatusCode == http.StatusBadRequest, res.StatusCode == http.StatusUnauthorized, res.StatusCode == http.StatusForbidden:
		return ErrRejected
	case res.StatusCode == http.StatusTooManyRequests:
		return ErrBusy
	default:
		return fmt.Errorf("%w: status %d", ErrUnreachable, res.StatusCode)
	}
}
