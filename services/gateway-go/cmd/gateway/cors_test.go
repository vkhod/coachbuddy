package main

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestWebOrigin(t *testing.T) {
	for raw, want := range map[string]string{
		"http://localhost:3000":       "http://localhost:3000",
		"https://cocoach.vkhod.dev/":  "https://cocoach.vkhod.dev",
		" https://cocoach.vkhod.dev ": "https://cocoach.vkhod.dev",
	} {
		if got, err := webOrigin(raw); err != nil || got != want {
			t.Errorf("%q: got %q, %v", raw, got, err)
		}
	}
	for _, bad := range []string{"", "*", "localhost:3000", "http://localhost:3000/s", "ftp://x", "https://a.dev?x=1", "https://u:p@a.dev"} {
		if _, err := webOrigin(bad); err == nil {
			t.Errorf("%q should be refused", bad)
		}
	}
}

func TestCORS(t *testing.T) {
	const app = "http://localhost:3000"
	reached := false
	h := corsMiddleware(app, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		reached = true
		w.WriteHeader(http.StatusOK)
	}))
	do := func(method, origin string) *httptest.ResponseRecorder {
		reached = false
		req := httptest.NewRequest(method, "/api/v1/plans", nil)
		if origin != "" {
			req.Header.Set("Origin", origin)
		}
		rr := httptest.NewRecorder()
		h.ServeHTTP(rr, req)
		return rr
	}

	rr := do(http.MethodOptions, app)
	if rr.Code != http.StatusNoContent || rr.Header().Get("Access-Control-Allow-Origin") != app ||
		rr.Header().Get("Access-Control-Allow-Credentials") != "true" || reached {
		t.Errorf("preflight from the app: %d %v", rr.Code, rr.Header())
	}
	if rr := do(http.MethodOptions, "https://evil.example"); rr.Code != http.StatusForbidden {
		t.Errorf("preflight from another site: want 403, got %d", rr.Code)
	}

	if rr := do(http.MethodPost, app); !reached || rr.Header().Get("Access-Control-Allow-Origin") != app {
		t.Errorf("POST from the app should pass with the CORS headers: %v", rr.Header())
	}
	for _, m := range []string{http.MethodPost, http.MethodPut, http.MethodDelete} {
		if rr := do(m, "https://evil.example"); rr.Code != http.StatusForbidden || reached {
			t.Errorf("%s from another site: want 403 before the handler, got %d", m, rr.Code)
		}
	}
	// A GET from another site reaches the handler, but without the CORS
	// headers the browser does not let that page read the answer; the cookie
	// is not sent with it anyway (SameSite=Strict).
	if rr := do(http.MethodGet, "https://evil.example"); !reached || rr.Header().Get("Access-Control-Allow-Origin") != "" {
		t.Errorf("GET from another site must not get CORS headers: %v", rr.Header())
	}
	if rr := do(http.MethodPost, ""); !reached || rr.Code != http.StatusOK {
		t.Errorf("no Origin (curl): should pass, got %d", rr.Code)
	}
	if rr := do(http.MethodGet, app); rr.Header().Values("Vary")[0] != "Origin" {
		t.Errorf("Vary: Origin missing: %v", rr.Header())
	}
}
