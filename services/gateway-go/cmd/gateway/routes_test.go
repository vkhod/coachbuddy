package main

import "testing"

// The uptime check calls /api/v1/health through Caddy, which passes only
// /api/* to the gateway; the containers' own check uses /health.
func TestHealthRoutes(t *testing.T) {
	want := map[string]bool{"GET /health": false, "GET /api/v1/health": false}
	for _, r := range publicRoutes(nil) {
		if _, ok := want[r.pattern]; ok {
			want[r.pattern] = true
		}
	}
	for p, found := range want {
		if !found {
			t.Errorf("public route %q is missing", p)
		}
	}
}
