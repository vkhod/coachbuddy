package keycheck

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/coachbuddy/gateway-go/internal/modelcatalog"
)

const key = "sk-secret-key-0123456789"

// provider fakes one provider: it records the request and answers status.
func provider(t *testing.T, status int) (*httptest.Server, *http.Request) {
	t.Helper()
	var got http.Request
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got = *r.Clone(context.Background())
		w.WriteHeader(status)
		// Like OpenAI, echo part of the key in the error text.
		_, _ = w.Write([]byte(`{"error":{"message":"Incorrect API key provided: sk-secr****6789"}}`))
	}))
	t.Cleanup(srv.Close)
	return srv, &got
}

func checker(provider, base string) *Checker {
	return &Checker{BaseURLs: map[string]string{provider: base}, Client: &http.Client{Timeout: 2 * time.Second}}
}

func TestCheck_RequestPerProvider(t *testing.T) {
	cases := []struct {
		provider, path, query string
		header                map[string]string
	}{
		{"gemini", "/v1beta/models", "pageSize=1", map[string]string{"x-goog-api-key": key}},
		{"openai", "/v1/models", "", map[string]string{"Authorization": "Bearer " + key}},
		{"anthropic", "/v1/models", "limit=1", map[string]string{"x-api-key": key, "anthropic-version": "2023-06-01"}},
	}
	for _, c := range cases {
		srv, got := provider(t, http.StatusOK)
		if err := checker(c.provider, srv.URL).Check(context.Background(), c.provider, key); err != nil {
			t.Fatalf("%s: %v", c.provider, err)
		}
		if got.Method != http.MethodGet || got.URL.Path != c.path || got.URL.RawQuery != c.query {
			t.Errorf("%s: asked %s %s?%s", c.provider, got.Method, got.URL.Path, got.URL.RawQuery)
		}
		for h, v := range c.header {
			if got.Header.Get(h) != v {
				t.Errorf("%s: header %s = %q", c.provider, h, got.Header.Get(h))
			}
		}
		if strings.Contains(got.URL.String(), key) {
			t.Errorf("%s: the key must not be in the URL", c.provider)
		}
	}
}

func TestCheck_StatusMapping(t *testing.T) {
	for status, want := range map[int]error{
		http.StatusOK:                  nil,
		http.StatusBadRequest:          ErrRejected, // Gemini: API_KEY_INVALID
		http.StatusUnauthorized:        ErrRejected, // OpenAI, Anthropic
		http.StatusForbidden:           ErrRejected,
		http.StatusTooManyRequests:     ErrBusy,
		http.StatusInternalServerError: ErrUnreachable,
		http.StatusServiceUnavailable:  ErrUnreachable,
		http.StatusNotFound:            ErrUnreachable,
	} {
		srv, _ := provider(t, status)
		err := checker("openai", srv.URL).Check(context.Background(), "openai", key)
		if !errors.Is(err, want) || (want == nil) != (err == nil) {
			t.Errorf("status %d: got %v, want %v", status, err, want)
		}
		if err != nil && strings.Contains(err.Error(), "sk-secr") {
			t.Errorf("status %d: the provider's text must not be in the error: %v", status, err)
		}
	}
}

func TestCheck_NoAnswer(t *testing.T) {
	slow := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		time.Sleep(500 * time.Millisecond)
	}))
	defer slow.Close()
	c := checker("gemini", slow.URL)
	c.Client.Timeout = 100 * time.Millisecond
	err := c.Check(context.Background(), "gemini", key)
	if !errors.Is(err, ErrUnreachable) || strings.Contains(err.Error(), key) {
		t.Errorf("timeout: want ErrUnreachable without the key, got %v", err)
	}

	err = checker("gemini", "http://127.0.0.1:1").Check(context.Background(), "gemini", key)
	if !errors.Is(err, ErrUnreachable) || strings.Contains(err.Error(), key) {
		t.Errorf("refused: want ErrUnreachable without the key, got %v", err)
	}

	if err := New().Check(context.Background(), "groq", key); !errors.Is(err, ErrUnknownProvider) {
		t.Errorf("unknown provider: got %v", err)
	}
}

// Every provider in the model list has a check, so a provider added to
// models.json without one fails here rather than at a coach's first save.
func TestDefaultBaseURLs_CoverTheCatalog(t *testing.T) {
	for _, p := range modelcatalog.Embedded().ProviderIDs() {
		if _, ok := DefaultBaseURLs[p]; !ok {
			t.Errorf("no base URL for %s", p)
		}
	}
}
