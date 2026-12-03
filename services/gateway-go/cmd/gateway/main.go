package main

import (
	"context"
	"errors"
	"fmt"
	"log"
	"net/http"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/coachbuddy/gateway-go/internal/auth"
	"github.com/coachbuddy/gateway-go/internal/clientip"
	"github.com/coachbuddy/gateway-go/internal/crypto"
	"github.com/coachbuddy/gateway-go/internal/handlers"
	"github.com/coachbuddy/gateway-go/internal/invites"
	"github.com/coachbuddy/gateway-go/internal/migrations"
	"github.com/coachbuddy/gateway-go/internal/modelcatalog"
	"github.com/coachbuddy/gateway-go/internal/store"
	"github.com/jackc/pgx/v5/pgxpool"
)

// requireEnv returns the value of a required setting or stops the gateway.
// Secrets and connection strings have no defaults in any environment.
func requireEnv(key string) string {
	v := strings.TrimSpace(os.Getenv(key))
	if v == "" {
		log.Fatalf("Required environment variable %s is not set (see .env.example)", key)
	}
	return v
}

func envOrDefault(key, fallback string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return fallback
}

// runInviteCommand handles "gateway invite ...", the only way to create
// sign-up codes (Phase 5 step 2). It needs Postgres only, and brings the
// schema up to date first, like the server does.
func runInviteCommand(args []string) int {
	if len(args) == 0 || args[0] == "-h" || args[0] == "help" {
		fmt.Fprint(os.Stderr, invites.Usage)
		return 2
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	pool, err := pgxpool.New(ctx, requireEnv("POSTGRES_DSN"))
	if err != nil {
		fmt.Fprintf(os.Stderr, "postgres: %v\n", err)
		return 1
	}
	defer pool.Close()
	if err := migrations.Up(ctx, pool); err != nil {
		fmt.Fprintf(os.Stderr, "postgres: %v\n", err)
		return 1
	}
	if err := invites.Run(ctx, pool, args, os.Stdout); err != nil {
		if errors.Is(err, invites.ErrUsage) {
			fmt.Fprint(os.Stderr, invites.Usage)
			return 2
		}
		fmt.Fprintf(os.Stderr, "invite: %v\n", err)
		return 1
	}
	return 0
}

func main() {
	if len(os.Args) > 1 && os.Args[1] == "invite" {
		os.Exit(runInviteCommand(os.Args[2:]))
	}

	port := envOrDefault("GATEWAY_PORT", "8080")
	jwtSecret := requireEnv("JWT_SECRET")
	masterKeyHex := requireEnv("MASTER_ENCRYPTION_KEY_HEX")
	internalToken := requireEnv("INTERNAL_GATEWAY_TOKEN")
	pgDSN := requireEnv("POSTGRES_DSN")
	mongoURI := requireEnv("MONGO_URI")
	mongoDB := envOrDefault("MONGO_DB", "coachbuddy")
	redisURL := requireEnv("REDIS_URL")
	agentsURL := envOrDefault("AGENTS_SERVICE_URL", "http://localhost:8081")
	mcpRustURL := envOrDefault("MCP_RUST_URL", "http://localhost:8082")
	shareBaseURL := envOrDefault("PUBLIC_SHARE_BASE_URL", "http://localhost:3000/s")
	// The web app's origin: the only one allowed to call with the session cookie.
	origin, err := webOrigin(envOrDefault("PUBLIC_WEB_ORIGIN", "http://localhost:3000"))
	if err != nil {
		log.Fatal(err)
	}

	// Proxies allowed to say who the client is (X-Forwarded-For), for the
	// per-address sign-in limit. Empty: none, the connection's address counts.
	clients, err := clientip.New(os.Getenv("TRUSTED_PROXIES"))
	if err != nil {
		log.Fatal(err)
	}

	// The provider and model list: embedded, or MODELS_FILE to replace it without a rebuild.
	catalog, err := modelcatalog.Load(os.Getenv("MODELS_FILE"))
	if err != nil {
		log.Fatalf("Invalid model list: %v", err)
	}

	vault, err := crypto.NewVault(masterKeyHex)
	if err != nil {
		log.Fatalf("Failed to initialize AES-256-GCM BYOK Vault: %v", err)
	}

	// The databases are required in every environment: stop if any is unreachable.
	ds, err := store.Open(context.Background(), vault, store.Config{
		PostgresDSN: pgDSN,
		MongoURI:    mongoURI,
		MongoDB:     mongoDB,
		RedisURL:    redisURL,
		Models:      catalog,
	})
	if err != nil {
		log.Fatalf("Cannot start without the databases: %v", err)
	}

	// Lent key (Phase 5 step 5): optional. With LENT_API_KEY set, coaches who
	// have saved no key of their own build plans with it, up to
	// LENT_MONTHLY_PLANS new plans each per calendar month (UTC).
	if key := os.Getenv("LENT_API_KEY"); key != "" {
		plans, err := strconv.Atoi(envOrDefault("LENT_MONTHLY_PLANS", "30"))
		if err != nil {
			log.Fatalf("LENT_MONTHLY_PLANS must be a whole number: %v", err)
		}
		lk := store.LentKey{Provider: envOrDefault("LENT_API_PROVIDER", "gemini"), Key: key, MonthlyPlans: plans}
		if err := ds.SetLentKey(lk); err != nil {
			log.Fatalf("lent key: %v", err)
		}
		log.Printf("Lent key on: %s, %d new plans per coach per month", lk.Provider, plans)
	}
	defer ds.Close()
	tm, err := auth.NewTokenManager(jwtSecret)
	if err != nil {
		log.Fatalf("Invalid JWT_SECRET: %v", err)
	}
	api := handlers.NewAPIHandler(ds, tm, agentsURL, mcpRustURL, shareBaseURL, internalToken)
	api.ClientIP = clients.Key

	mux := http.NewServeMux()

	// Public routes
	mux.HandleFunc("GET /health", api.Health)
	mux.HandleFunc("POST /api/v1/auth/register", api.Register)
	mux.HandleFunc("POST /api/v1/auth/login", api.Login)
	mux.HandleFunc("POST /api/v1/auth/logout", api.Logout)
	mux.HandleFunc("GET /api/v1/share/{code}", api.ResolveShareLink)

	// Authenticated routes: a valid session cookie is required
	authMux := http.NewServeMux()
	authMux.HandleFunc("GET /api/v1/auth/me", api.GetMe)
	authMux.HandleFunc("PUT /api/v1/auth/profile", api.UpdateProfile)

	authMux.HandleFunc("GET /api/v1/settings/keys", api.ListKeys)
	authMux.HandleFunc("POST /api/v1/settings/keys", api.SaveKey)
	authMux.HandleFunc("DELETE /api/v1/settings/keys/{id}", api.DeleteKey)

	authMux.HandleFunc("GET /api/v1/settings/models", api.ListModels)
	authMux.HandleFunc("GET /api/v1/settings/agents", api.GetAgentPrefs)
	authMux.HandleFunc("PUT /api/v1/settings/agents", api.SaveAgentPrefs)
	authMux.HandleFunc("GET /api/v1/settings/runs", api.ListAgentRuns)

	authMux.HandleFunc("POST /api/v1/plans", api.CreatePlan)
	authMux.HandleFunc("GET /api/v1/plans", api.ListPlans)
	authMux.HandleFunc("GET /api/v1/plans/{id}", api.GetPlan)
	authMux.HandleFunc("DELETE /api/v1/plans/{id}", api.DeletePlan)
	authMux.HandleFunc("GET /api/v1/plans/{id}/events", api.StreamPlanEvents)
	authMux.HandleFunc("POST /api/v1/plans/{id}/share", api.CreateShareLink)
	authMux.HandleFunc("POST /api/v1/plans/{id}/sections/{section}/regenerate", api.RegenerateSection)
	authMux.HandleFunc("GET /api/v1/plans/{id}/revisions", api.ListRevisions)
	authMux.HandleFunc("GET /api/v1/plans/{id}/revisions/{n}", api.GetRevision)
	authMux.HandleFunc("POST /api/v1/plans/{id}/revisions/{n}/restore", api.RestoreRevision)

	mux.Handle("/api/v1/", tm.Middleware()(authMux))

	srv := &http.Server{
		Addr:              ":" + port,
		Handler:           corsMiddleware(origin, mux),
		ReadHeaderTimeout: 10 * time.Second,
	}

	// On SIGTERM (docker stop): stop taking requests, then let running plan
	// generations record themselves as failed instead of staying pending.
	stop, stopCancel := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stopCancel()
	go func() {
		<-stop.Done()
		ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
		defer cancel()
		_ = srv.Shutdown(ctx)
	}()

	log.Printf("CoachBuddy Go API Gateway & AES-256-GCM BYOK Vault listening on :%s", port)
	if err := srv.ListenAndServe(); err != nil && err != http.ErrServerClosed {
		log.Fatalf("Gateway server error: %v", err)
	}
	<-stop.Done()
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	if err := api.Shutdown(ctx); err != nil {
		log.Printf("Plan generations still running at shutdown: %v", err)
	}
}
