package main

import (
	"fmt"
	"net/http"
	"net/url"
	"strings"
)

// webOrigin checks PUBLIC_WEB_ORIGIN: the app's address as the browser sees
// it, scheme and host only (http://localhost:3000, https://cocoach.vkhod.dev).
func webOrigin(raw string) (string, error) {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" ||
		(u.Path != "" && u.Path != "/") || u.RawQuery != "" || u.Fragment != "" || u.User != nil {
		return "", fmt.Errorf("PUBLIC_WEB_ORIGIN must be scheme and host only, like http://localhost:3000; got %q", raw)
	}
	return u.Scheme + "://" + u.Host, nil
}

// corsMiddleware lets the web app at origin call the gateway with the session
// cookie (Phase 5 step 3). A cookie needs Allow-Credentials, and that needs
// the exact origin instead of "*".
//
// A request that changes something (anything but GET, HEAD and OPTIONS) and
// carries an Origin other than the app's is refused with 403. The cookie is
// SameSite=Strict already; this is the second lock against another site
// making the coach's browser send a request. Requests without an Origin
// (curl, the health check) are not browser requests started by a page and
// pass, as before.
func corsMiddleware(origin string, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Add("Vary", "Origin")
		got := r.Header.Get("Origin")
		allowed := got == origin
		if allowed {
			w.Header().Set("Access-Control-Allow-Origin", origin)
			w.Header().Set("Access-Control-Allow-Credentials", "true")
		}
		if r.Method == http.MethodOptions {
			if !allowed {
				http.Error(w, `{"error":"origin not allowed"}`, http.StatusForbidden)
				return
			}
			w.Header().Set("Access-Control-Allow-Methods", "GET, POST, PUT, DELETE, OPTIONS")
			w.Header().Set("Access-Control-Allow-Headers", "Content-Type, Accept")
			w.Header().Set("Access-Control-Max-Age", "600")
			w.WriteHeader(http.StatusNoContent)
			return
		}
		if got != "" && !allowed && r.Method != http.MethodGet && r.Method != http.MethodHead {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusForbidden)
			_, _ = w.Write([]byte(`{"error":"origin not allowed"}`))
			return
		}
		next.ServeHTTP(w, r)
	})
}
