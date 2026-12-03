# CoachBuddy — Go API Gateway & AES-256-GCM BYOK Key Vault (`gateway-go`)

High-concurrency API Gateway written in **Go**, handling:
- **Lent key (optional)**: set `LENT_API_KEY` (with `LENT_API_PROVIDER`, default `gemini`, and `LENT_MONTHLY_PLANS`, default 30) and coaches who have saved no key of their own build plans with it, up to that many new plans each per calendar month (UTC), counted in Postgres. Changes to a plan are not counted. The key stays on the server.
- **Key check**: a coach's provider key is saved only after the provider accepts it in a free test call (listing its models). A rejected key gets a clear message and is not stored.
- **Coach Authentication**: invite-only registration, login and profile management stored in **PostgreSQL**. The session is a signed JWT (`HS256`) in an httpOnly, Secure, SameSite=Strict cookie (`__Host-cb_session`); JavaScript in the app never sees it. CORS allows only the web app's origin (`PUBLIC_WEB_ORIGIN`). Sign-up needs a single-use invite code made on the server with `gateway invite create` (see "Invite codes" below).
- **BYOK (Bring Your Own Key) Security Vault**: **AES-256-GCM** envelope encryption (`internal/crypto/vault.go`) with random 12-byte nonces per key, masking keys (`sk-p••••9x8Z`) on all API responses, and decrypting keys strictly in-memory for ephemeral dispatch to the Python Google ADK Multi-Agent service.
- **Per-Agent LLM Routing**: a coach picks one model for all agents or one per agent (`parser`, `warmup`, `scaling`, `injury`, `timeline`) from `internal/modelcatalog/models.json` (`GET /api/v1/settings/models`, `GET` and `PUT /api/v1/settings/agents`). `GET /api/v1/settings/runs` lists the agent runs per revision.
- **Real-time SSE Proxy**: Subscribes to **Redis Pub/Sub** (`session:events:{id}`) to stream plan progress, section by section, to the Next.js PWA (`GET /api/v1/plans/{id}/events`). Sections can be regenerated with an instruction; each change is a revision that can be restored.
- **Short-Link & QR Code Sharing**: Coordinates with `mcp-rust` (`POST /tools/qr`) to generate crisp SVG QR codes and serves public athlete/co-coach views (`GET /api/v1/share/{code}`).

## Invite codes

Sign-up is invite only. Codes are made, listed and revoked with a command in the gateway binary, never over HTTP. It needs `POSTGRES_DSN` and brings the schema up to date first.

```bash
# In Docker Compose (local or on the server)
docker compose exec gateway-go /app/gateway invite create -note "for Dana"
docker compose exec gateway-go /app/gateway invite list
docker compose exec gateway-go /app/gateway invite revoke 27cf8c82

# On the host
go run ./cmd/gateway invite create -days 14 -count 3
```

- `create` prints each code once, for example `7KQ2-M9XD-4TRB-HC0W  expires 2026-12-10 10:36 UTC  id c397416b`. Only a hash is stored, so a lost code cannot be shown again; revoke it and make a new one. `-days` 1 to 90 (default 7), `-count` 1 to 20, `-note` up to 120 characters.
- A code works once. Case, spaces and dashes do not matter when it is typed.
- Send a coach the link `<app address>/login?invite=<code>`: it opens "Create account" with the code filled in.
