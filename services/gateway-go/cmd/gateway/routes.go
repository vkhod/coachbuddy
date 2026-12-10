package main

import (
	"net/http"

	"github.com/coachbuddy/gateway-go/internal/auth"
	"github.com/coachbuddy/gateway-go/internal/handlers"
)

// route is one HTTP route: a net/http pattern ("GET /api/v1/plans/{id}")
// and its handler.
type route struct {
	pattern string
	handler http.HandlerFunc
}

// publicRoutes need no session.
func publicRoutes(api *handlers.APIHandler) []route {
	return []route{
		{"GET /health", api.Health},
		// The same check under /api/, the only path Caddy passes to the
		// gateway, for the uptime check (.github/workflows/uptime.yml).
		{"GET /api/v1/health", api.Health},
		{"POST /api/v1/auth/register", api.Register},
		{"POST /api/v1/auth/login", api.Login},
		{"POST /api/v1/auth/logout", api.Logout},
		{"GET /api/v1/share/{code}", api.ResolveShareLink},
	}
}

// coachRoutes need a valid session cookie, and act for that coach only.
// access_test.go calls every one of them as another coach: a route added here
// fails that test until it is listed there too.
func coachRoutes(api *handlers.APIHandler) []route {
	return []route{
		{"GET /api/v1/auth/me", api.GetMe},
		{"PUT /api/v1/auth/profile", api.UpdateProfile},

		{"GET /api/v1/settings/keys", api.ListKeys},
		{"POST /api/v1/settings/keys", api.SaveKey},
		{"DELETE /api/v1/settings/keys/{id}", api.DeleteKey},

		{"GET /api/v1/settings/models", api.ListModels},
		{"GET /api/v1/settings/agents", api.GetAgentPrefs},
		{"PUT /api/v1/settings/agents", api.SaveAgentPrefs},
		{"GET /api/v1/settings/runs", api.ListAgentRuns},

		{"POST /api/v1/plans", api.CreatePlan},
		{"GET /api/v1/plans", api.ListPlans},
		{"GET /api/v1/plans/{id}", api.GetPlan},
		{"DELETE /api/v1/plans/{id}", api.DeletePlan},
		{"GET /api/v1/plans/{id}/events", api.StreamPlanEvents},
		{"POST /api/v1/plans/{id}/share", api.CreateShareLink},
		{"POST /api/v1/plans/{id}/sections/{section}/regenerate", api.RegenerateSection},
		{"GET /api/v1/plans/{id}/revisions", api.ListRevisions},
		{"GET /api/v1/plans/{id}/revisions/{n}", api.GetRevision},
		{"POST /api/v1/plans/{id}/revisions/{n}/restore", api.RestoreRevision},
	}
}

// newRouter is the gateway's whole HTTP handler: CORS, the public routes,
// and the coach routes behind the session check.
func newRouter(api *handlers.APIHandler, tm *auth.TokenManager, origin string) http.Handler {
	mux := http.NewServeMux()
	for _, rt := range publicRoutes(api) {
		mux.HandleFunc(rt.pattern, rt.handler)
	}
	authMux := http.NewServeMux()
	for _, rt := range coachRoutes(api) {
		authMux.HandleFunc(rt.pattern, rt.handler)
	}
	mux.Handle("/api/v1/", tm.Middleware()(authMux))
	return corsMiddleware(origin, mux)
}
