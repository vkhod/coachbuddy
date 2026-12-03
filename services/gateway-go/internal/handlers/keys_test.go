package handlers

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/coachbuddy/gateway-go/internal/keycheck"
)

// stubKeyCheck answers every check with err and records what it was asked.
type stubKeyCheck struct {
	mu    sync.Mutex
	err   error
	calls []string // "provider:key"
}

func (s *stubKeyCheck) Check(_ context.Context, provider, key string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.calls = append(s.calls, provider+":"+key)
	return s.err
}

func saveKey(api *APIHandler, body string) *httptest.ResponseRecorder {
	ctx := requestAs(http.MethodPost, "/api/v1/settings/keys", "coach-1", "").Context()
	r := httptest.NewRequest(http.MethodPost, "/api/v1/settings/keys", strings.NewReader(body)).WithContext(ctx)
	rr := httptest.NewRecorder()
	api.SaveKey(rr, r)
	return rr
}

const testKey = "AIzaSy-test-key-0123456789"

func TestSaveKey_SavedOnlyWhenTheProviderAccepts(t *testing.T) {
	cases := []struct {
		name     string
		checkErr error
		status   int
		message  string
	}{
		{"accepted", nil, http.StatusCreated, `"key"`},
		{"rejected", keycheck.ErrRejected, http.StatusBadRequest, "Google Gemini did not accept this key"},
		{"busy", keycheck.ErrBusy, http.StatusServiceUnavailable, "limiting requests"},
		{"unreachable", fmt.Errorf("%w: dial tcp: i/o timeout", keycheck.ErrUnreachable), http.StatusBadGateway, "Could not reach Google Gemini"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			api, ds := newTestAPIHandler(t)
			stub := &stubKeyCheck{err: c.checkErr}
			api.KeyCheck = stub
			rr := saveKey(api, `{"provider":" Gemini ","apiKey":"  `+testKey+`  ","isPrimary":true}`)
			if rr.Code != c.status || !strings.Contains(rr.Body.String(), c.message) {
				t.Fatalf("want %d with %q, got %d %s", c.status, c.message, rr.Code, rr.Body)
			}
			if len(stub.calls) != 1 || stub.calls[0] != "gemini:"+testKey {
				t.Errorf("the trimmed key should be checked once with the provider id, got %v", stub.calls)
			}
			saved, ok := ds.savedKeys["gemini"]
			if (c.checkErr == nil) != ok || (ok && saved != testKey) {
				t.Errorf("saved %q (present %v); a key is stored only when accepted", saved, ok)
			}
			if strings.Contains(rr.Body.String(), "AIzaSy") {
				t.Errorf("the answer must not repeat the key: %s", rr.Body)
			}
		})
	}
}

func TestSaveKey_InputCheckedBeforeAnyCall(t *testing.T) {
	api, ds := newTestAPIHandler(t)
	stub := &stubKeyCheck{}
	api.KeyCheck = stub
	for body, want := range map[string]string{
		`{"provider":"groq","apiKey":"x"}`:   `provider \"groq\" is not offered`,
		`{"provider":"gemini","apiKey":" "}`: "apiKey is required",
		`not json`:                           "invalid JSON",
	} {
		rr := saveKey(api, body)
		if rr.Code != http.StatusBadRequest || !strings.Contains(rr.Body.String(), want) {
			t.Errorf("%s: want 400 with %q, got %d %s", body, want, rr.Code, rr.Body)
		}
	}
	if len(stub.calls) != 0 || len(ds.savedKeys) != 0 {
		t.Errorf("bad input must not reach the provider or the store: calls %v, saved %v", stub.calls, ds.savedKeys)
	}
}

func TestSaveKey_StoreErrorAfterAcceptedKey(t *testing.T) {
	api, ds := newTestAPIHandler(t)
	api.KeyCheck = &stubKeyCheck{}
	ds.fail = errors.New("connection refused")
	if rr := saveKey(api, `{"provider":"openai","apiKey":"sk-test"}`); rr.Code != http.StatusInternalServerError {
		t.Errorf("want 500, got %d %s", rr.Code, rr.Body)
	}
}
