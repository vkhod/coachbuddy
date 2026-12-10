# Go API Gateway & BYOK Security Vault — Agent Rules (`services/gateway-go`)

This directory contains `gateway-go` (`:8080`), the Go 1.27 API Gateway, JWT Auth provider, AES-256-GCM BYOK Key Vault, Redis SSE streamer, and public share coordinator.

---

## 1. Directory Layout

- `cmd/gateway/main.go`: Entry point and HTTP server configuration. `cmd/gateway/routes.go`: every route, public and coach (`coachRoutes`), and `newRouter`. `cmd/gateway/access_test.go`: two coaches over the real router and databases (Phase 5 step 7). `cmd/gateway/cors.go`: CORS for the one web origin (`PUBLIC_WEB_ORIGIN`) with credentials, and the Origin check on writes.
- `internal/auth/`: JWT (`HS256`) token generation and verification, the session cookie (`session.go`), and the auth middleware.
- `internal/crypto/`: `Vault` implementation (`vault.go`, `vault_test.go`) performing AES-256-GCM envelope encryption/decryption and key masking.
- `internal/invites/`: invite codes for sign-up (Phase 5 step 2) and the `gateway invite` command (`cli.go`). Codes are 16 characters of Crockford base32, shown as `XXXX-XXXX-XXXX-XXXX`; only their SHA-256 is stored (`invite_codes`). `Normalize` ignores case, spaces and dashes and reads O, I, L as 0, 1, 1.
- `internal/clientip/`: the client's address for the per-address sign-in limit (Phase 5 step 6): `X-Forwarded-For` read from the right, only from the proxies in `TRUSTED_PROXIES`; IPv6 grouped by /64.
- `internal/keycheck/`: the test call that checks a key before it is saved (Phase 5 step 4): each provider's model list, asked for one model.
- `internal/handlers/`: HTTP handlers. `handlers.go`: health, auth, BYOK vault and routing settings (`PUT /api/v1/settings/agents` saves only the roles it names; an empty `modelIdentifier` clears that role, which then follows `global`), `GET /api/v1/settings/runs` (the coach's latest `agent_runs`, newest first, with the WOD title; `?limit=` 1 to 50), the mcp-rust QR call. `plans.go`: asynchronous plan generation, plan read/list/delete, the SSE stream. `revisions.go`: section regeneration, the revision list, reading and restoring a revision. `share.go`: share links and the athlete and coach views (`/api/v1/share/{code}`).
- `internal/contract/`: generated from `schema/` by `scripts/gen-schema` (do not edit); `contract_test.go` checks the shared examples.
- `internal/migrations/`: the Postgres schema as numbered goose migrations (`00001_initial.sql`, ...), embedded in the binary. `store.Open` applies the missing ones at start, under a Postgres session lock, and fails if one fails. Add a change as the next numbered file with `-- +goose Up` and `-- +goose Down`; never edit a merged file. There is no `init.sql` (removed in Phase 5 step 1).
- `internal/models/`: Request/response DTOs and domain structures (`camelCase` JSON tags).
- `internal/store/`: Storage on PostgreSQL (`pgx`: coaches, keys, agent preferences, share links), MongoDB (`plans`, `plan_images` for the screenshots, `agent_runs` for the traces, `plan_revisions` with one record per revision) and Redis (plan progress events). All three are required; `store.Open` fails if one is unreachable. `integration_test.go` runs against real databases when the `GATEWAY_TEST_*` variables are set (CI sets them).

---

## 2. Key Guardrails & Conventions

1. **Envelope Encryption (`internal/crypto/vault.go`)**:
   - Always generate a cryptographically random 12-byte nonce (`crypto/rand`) per encryption operation.
   - Never return decrypted keys in any HTTP response; use `MaskAPIKey` before serializing `ProviderKeyStatus` or `VaultSettings`.
   - Decrypted keys may only be attached to internal outbound requests to `agents-python` (`:8081`).
2. **Storage and Upstream Failures**:
   - If `agents-python` or `mcp-rust` is unreachable or returns an error, return the error to the client (for example `502` with a clear message). Never build or substitute plan content in the gateway.
   - Postgres, MongoDB and Redis are required in every environment. A database error is returned (500, or 503 for the event stream), never replaced by in-memory data. The only in-memory store is the fake in `internal/handlers/fake_store_test.go`.
   - The QR code comes only from mcp-rust (`/tools/qr`). If it fails, creating a share link answers 502 and saves nothing.
   - `GET /health` checks Postgres, MongoDB, Redis and mcp-rust and answers 503 if any is down. The body names the failing dependency; the reason goes to the log only. `GET /api/v1/health` is the same handler under `/api/`, the only path Caddy passes on, for the uptime check (`.github/workflows/uptime.yml`).
   - Handlers depend on the `handlers.Store` interface, implemented by `*store.DataStore`. The test fake (`fake_store_test.go`) can fail per call: `fail`, `createPlanErr`, `savePlanErr`, `eventsErr`, `pingErrs`.
   - MongoDB decodes nested documents as `primitive.M` / `primitive.A`, which fail a `.(map[string]interface{})` assertion. Pass every document read from MongoDB through `plainDoc` (`internal/store/store.go`) first.
   - The generated Go request types do not reject unknown fields; handlers that decode a contract request add a strict decode.
   - Every authenticated route requires a valid token (no demo coach), and every session, share and key operation checks that the record belongs to the caller.
3. **Plan generation (asynchronous, Phase 2 step 10)**:
   - `POST /api/v1/plans` validates the request against the contract (`contract.CreatePlanRequest`, plus a check for unknown fields), stores the screenshot under `input.imageRef`, saves the plan with its owner and every section `pending`, answers `202 {planId}`, and calls agents-python in the background (`GenerateTimeout`, 5 minutes).
   - agents-python publishes one `PlanEvent` per section to Redis, each carrying the plan as it stands. The gateway stores each valid snapshot as progress (only the gateway writes plan documents), then saves the final plan, moves `agentRuns` to `agent_runs`, and publishes the closing `plan` event. The owner and `createdAt` are always the gateway's.
   - Any failure (agents unreachable, an error status, a timeout, a plan that does not match the contract, a shutdown) marks every unfinished section `failed` with the reason and publishes `plan` `failed`. Sections that finished are kept; when the warm-up is not done, a kept timeline is marked `provisional` (the same rule as agents-python). A plan deleted during generation stays deleted.
   - `Shutdown` (called on SIGTERM) cancels running generations and waits until they have recorded their failure, so no plan stays `pending`.
4. **Refinement and versions (Phase 2 step 11)**:
   - `POST /api/v1/plans/{id}/sections/{section}/regenerate` (`warmup`, `parts`, `injuries`, `timeline`; never `wod`) validates `contract.RegenerateSectionRequest` strictly, needs a finished plan whose WOD was read (409 otherwise), moves the plan to revision n+1 with the section `pending` and its content removed, answers 202, and calls agents-python's `/api/v1/regenerate` in the background with the plan as it was at n. Same job as a new plan (`planJob`, `generate`).
   - `GET /api/v1/plans/{id}/revisions` lists `contract.PlanRevision` entries (change, sections built, state); `GET .../revisions/{n}` returns the plan as it was; `POST .../revisions/{n}/restore` copies it into a new revision, without a model call, and publishes a closing `plan` event.
   - Every change is a new revision; nothing is overwritten. A failed regeneration is a revision with that section failed; the earlier one can be restored.
   - One change at a time: `AdvancePlan` moves a plan only from the revision the change started from (409 otherwise), and `SavePlan` writes only while the plan is still at the document's revision, so an older job cannot overwrite a newer revision.
   - Agent runs are stored per revision (`agent_runs` `_id` = `planId:revision`). Deleting a plan deletes its revisions.
5. **SSE Streaming**:
   - `GET /api/v1/plans/{id}/events` checks the owner before the stream opens, replays the buffered events of the plan's current revision (older ones stay in the replay list and are skipped) and ends at the `plan` event. For a finished plan whose events have expired it sends one closing event built from the stored plan.
   - Ensure SSE endpoints set `Content-Type: text/event-stream`, `Cache-Control: no-cache`, and flush via `http.Flusher` on each event.
6. **Share links**:
   - Both views are built by copying named fields (`share.go`), so a new plan field stays private until added there on purpose. `input` (comment, screenshot reference), section errors and agent runs are never shared. The athlete view has the WOD, the tiers and the timeline; the coach view adds the warm-up, `today`, injuries, cues, details and timeline warnings. A new link is the athlete view unless the request says `{"includeCoachNotes": true}`.
7. **Invite-only sign-up (Phase 5 step 2)**:
   - `POST /api/v1/auth/register` needs `inviteCode`: 400 without one, 403 for a code that is unknown, used, revoked or expired (one message for all four). `store.RegisterCoach` redeems the code and creates the coach in one transaction; the code is checked before the email, so without a valid code the answer does not say whether an email has an account, and a sign-up that fails afterwards (email taken) leaves the code open. `invite_codes.used_by` is a deferred foreign key for that order.
   - The only way to make a code is the command, run where the gateway runs: `gateway invite create [-days N] [-count N] [-note TEXT]`, `gateway invite list`, `gateway invite revoke CODE|ID`. It needs `POSTGRES_DSN` only and applies the migrations first. There is no HTTP route that creates, lists or revokes codes; do not add one.
   - Coaches are created only through `RegisterCoach`; `createCoach` is unexported so nothing else can skip the invite.
8. **Session cookie (Phase 5 step 3)**:
   - Sign-up and sign-in set the session as the cookie `__Host-cb_session` (`auth.StartSession`): HttpOnly, Secure, SameSite=Strict, Path=/, 7 days. The token is never in a response body. `POST /api/v1/auth/logout` (public) clears it.
   - `auth.Middleware` reads only that cookie: no `Authorization` header, no `?token=` (the SSE stream uses the cookie too, via `EventSource(..., {withCredentials: true})`). A bad or expired cookie is cleared with the 401. A session older than 24 hours gets a fresh 7-day cookie on its next request.
   - CORS allows exactly `PUBLIC_WEB_ORIGIN` (default `http://localhost:3000`, scheme and host only) with `Access-Control-Allow-Credentials: true`; never `*`. A POST, PUT or DELETE with any other `Origin` is refused with 403 before the handler. Requests without `Origin` (curl, health checks) pass.
   - `localhost` and `127.0.0.1` are different sites to a browser: open the app and the gateway under the same host name, or the Strict cookie is not sent.
   - Tokens are not stored on the server; sign-out drops the cookie, and a copied token stays valid until it expires.
9. **Key check before saving (Phase 5 step 4)**:
   - `POST /api/v1/settings/keys` checks the provider against the model list (400 before any call), then asks the provider with the key (`keycheck.Checker`, 10 s): Gemini `GET /v1beta/models?pageSize=1` with `x-goog-api-key`, OpenAI `GET /v1/models` with `Authorization: Bearer`, Anthropic `GET /v1/models?limit=1` with `x-api-key`. Listing models is not billed and sends no prompt.
   - Only the status is used: 200 saves the key; 400, 401 and 403 answer 400 "<Provider> did not accept this key" (Gemini answers a bad key with 400 `API_KEY_INVALID`); 429 answers 503; anything else, a timeout or a network error answers 502. In every case but 200 nothing is saved. The provider's error text is never passed on or logged (OpenAI's repeats part of the key), and the key never goes in a URL.
   - The check does not prove the account has credit; a key without quota fails at the first plan, with the provider's reason on the failed section. Keys saved before this step are not checked again.
   - Tests never reach a provider: `newTestAPIHandler` sets `api.KeyCheck` to a stub, and `keycheck_test.go` uses httptest servers. A provider added to `models.json` needs a case in `keycheck.Check` and a base URL (a test fails otherwise).
10. **Lent key (Phase 5 step 5)**:
   - Optional, from the environment only: `LENT_API_KEY` (empty: off), `LENT_API_PROVIDER` (default `gemini`, must be in `models.json`), `LENT_MONTHLY_PLANS` (default 30). Set once at start with `store.SetLentKey`; never stored in a database, logged or returned.
   - `store.RoutingFor` decides the keys for every model call: a coach with saved keys always uses them (`store.ErrKeyUnusable` when none can be used, never the lent key); a coach with no saved key gets the lent key with its provider's default model for every role; otherwise `store.ErrNoKey`. Handlers answer 400 for both errors ("Add an AI key in Settings before ..."), without the coach id.
   - Only new plans are counted (`lent_key_usage`, one row per coach and month, UTC, migration `00003`). `TakeLentPlan` checks the cap and counts in one `INSERT ... ON CONFLICT DO UPDATE ... WHERE plans < cap`, so plans started at once cannot pass the cap; at the cap `POST /api/v1/plans` answers 429 with the number and the day it resets. A plan that cannot be started (screenshot or plan not saved) is given back with `ReturnLentPlan`; a plan that starts and then fails is not. Changes to a plan (regenerate) use the lent key without counting.
   - `GET /api/v1/settings/keys` adds `lentKey`: `{provider, providerLabel, used, monthlyPlans, resetsOn, inUse}` or `null`; `inUse` is true when the coach has no key of their own.
11. **Rate limits (Phase 5 step 6)**:
   - Sliding windows in Redis (`store/ratelimit.go`): one sorted set per limit and subject (`cb:rate:<name>:<subject>`), one entry per counted request, checked and added in one Lua script so requests sent together cannot pass the limit. The set expires one window after its newest entry. `handlers/ratelimit.go` holds the numbers.
   - `login`: 10 per client address per 15 minutes. Every sign-in takes a place before the password is checked and gives it back unless the email or password was wrong; sign-ups take one too and keep it only for a bad invite code (403). Over the limit even the right password gets 429, so guessing cannot go on.
   - `build`: 20 per coach per hour, new plans and section changes together (both call the models). Taken after the input and key checks and before the lent key's monthly place; given back when the plan cannot start (lent cap, database error, a change that lost the race). Restoring a version calls no model and is not counted.
   - Over a limit: 429 with `Retry-After` (seconds) and a message with the wait in whole minutes, shown to the coach as is. Redis not answering: 503, nothing done (no limit-free fallback).
   - The client address: the connection's own unless it comes from a proxy in `TRUSTED_PROXIES` (addresses or CIDR ranges, comma-separated, empty by default); then the rightmost `X-Forwarded-For` entry that is not a trusted proxy. Phase 6 sets it to Caddy's address.
12. **Cross-coach access (Phase 5 step 7)**:
   - `cmd/gateway/access_test.go` signs two coaches up through the router, gives one of them a key, agent preferences, agent runs, a plan with three revisions and a share link, and calls every route in `coachRoutes` as the other. Routes on another coach's record answer 404, as for a record that does not exist; answers never name the other coach's ids, key or email; and the first coach's own reads are byte for byte the same afterwards. A new coach route fails the test until it has a check there.
   - It runs on a Postgres database and a MongoDB database of its own (created and dropped by the test), so it can run alongside the store tests, which reset theirs.

---

## 3. Commands

```bash
# Run all unit & vault crypto tests (integration tests skip without databases)
go test -v ./...

# Include the store integration tests against local databases
GATEWAY_TEST_POSTGRES_DSN='postgres://...' GATEWAY_TEST_MONGO_URI='mongodb://...' \
GATEWAY_TEST_REDIS_URL='redis://...' go test ./internal/store/

# The store integration tests drop the Postgres tables and the MongoDB database they run against:
# never point them at a database another check or a running gateway is using.

# Start the gateway locally on :8080
go run ./cmd/gateway

# Calls with curl keep the session in a cookie jar:
#   curl -c jar -b jar localhost:8080/api/v1/auth/login -d '{"email":"...","password":"..."}'
#   curl -b jar localhost:8080/api/v1/auth/me

# Sign-up codes (POSTGRES_DSN set); in Docker Compose:
#   docker compose exec gateway-go /app/gateway invite create -note "for Dana"
go run ./cmd/gateway invite create -days 7 -note "for Dana"
go run ./cmd/gateway invite list
```
