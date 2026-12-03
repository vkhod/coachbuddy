package main

// Phase 5 step 7: two coaches on the real router, the real session cookie and
// real databases. Coach Alpha has a key, agent preferences, agent runs, and a
// plan with three revisions and a share link. Coach Beta calls every coach
// route against Alpha's records and must get nothing: no read, no change, no
// hint. Runs when the GATEWAY_TEST_* variables are set, as in CI.

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/coachbuddy/gateway-go/internal/auth"
	"github.com/coachbuddy/gateway-go/internal/crypto"
	"github.com/coachbuddy/gateway-go/internal/handlers"
	"github.com/coachbuddy/gateway-go/internal/invites"
	"github.com/coachbuddy/gateway-go/internal/modelcatalog"
	"github.com/coachbuddy/gateway-go/internal/models"
	"github.com/coachbuddy/gateway-go/internal/store"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"go.mongodb.org/mongo-driver/mongo"
	"go.mongodb.org/mongo-driver/mongo/options"
)

// okKeyCheck accepts every key: no provider is called from a test.
type okKeyCheck struct{}

func (okKeyCheck) Check(context.Context, string, string) error { return nil }

// accessEnv is one gateway on fresh databases of its own: a new Postgres
// database (so the store tests, which reset theirs, run alongside) and a new
// MongoDB database.
type accessEnv struct {
	t     *testing.T
	ds    *store.DataStore
	pool  *pgxpool.Pool
	srv   *httptest.Server
	alpha *coachClient
	beta  *coachClient
}

type coachClient struct {
	t      *testing.T
	srv    *httptest.Server
	client *http.Client
	id     string
	email  string
}

func newAccessEnv(t *testing.T) *accessEnv {
	t.Helper()
	pg, mg, rd := os.Getenv("GATEWAY_TEST_POSTGRES_DSN"), os.Getenv("GATEWAY_TEST_MONGO_URI"), os.Getenv("GATEWAY_TEST_REDIS_URL")
	if pg == "" || mg == "" || rd == "" {
		t.Skip("set GATEWAY_TEST_POSTGRES_DSN, GATEWAY_TEST_MONGO_URI and GATEWAY_TEST_REDIS_URL to run the access tests")
	}
	ctx := context.Background()
	name := "cb_access_" + strings.ReplaceAll(uuid.NewString()[:8], "-", "")

	admin, err := pgx.Connect(ctx, pg)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := admin.Exec(ctx, "CREATE DATABASE "+name); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_, _ = admin.Exec(context.Background(), "DROP DATABASE IF EXISTS "+name+" WITH (FORCE)")
		_ = admin.Close(context.Background())
	})
	u, err := url.Parse(pg)
	if err != nil {
		t.Fatal(err)
	}
	u.Path = "/" + name
	dsn := u.String()

	vault, err := crypto.NewVault(strings.Repeat("ab", 32))
	if err != nil {
		t.Fatal(err)
	}
	ds, err := store.Open(ctx, vault, store.Config{PostgresDSN: dsn, MongoURI: mg, MongoDB: name, RedisURL: rd, Models: modelcatalog.Embedded()})
	if err != nil {
		t.Fatalf("store.Open: %v", err)
	}
	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	mc, err := mongo.Connect(ctx, options.Client().ApplyURI(mg))
	if err != nil {
		t.Fatal(err)
	}

	// agents-python answers every call with an error, so a change ends with
	// its section failed; mcp-rust draws a stand-in QR code.
	agents := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, `{"detail":"stand-in agents"}`, http.StatusInternalServerError)
	}))
	mcp := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, `{"svg":"<svg xmlns=\"http://www.w3.org/2000/svg\"/>"}`)
	}))

	tm, err := auth.NewTokenManager("access-test-jwt-secret-at-least-32-chars")
	if err != nil {
		t.Fatal(err)
	}
	api := handlers.NewAPIHandler(ds, tm, agents.URL, mcp.URL, "http://localhost:3000/s", "access-test-internal")
	api.KeyCheck = okKeyCheck{}
	// The session cookie is Secure, so the coaches talk TLS.
	srv := httptest.NewTLSServer(newRouter(api, tm, "http://localhost:3000"))

	t.Cleanup(func() {
		srv.Close()
		sctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		_ = api.Shutdown(sctx)
		agents.Close()
		mcp.Close()
		_ = mc.Database(name).Drop(context.Background())
		_ = mc.Disconnect(context.Background())
		pool.Close()
		ds.Close()
	})

	env := &accessEnv{t: t, ds: ds, pool: pool, srv: srv}
	env.alpha = env.register("alpha@box.test")
	env.beta = env.register("beta@box.test")
	return env
}

// register signs a coach up with a fresh invite code; the client keeps the cookie.
func (e *accessEnv) register(email string) *coachClient {
	e.t.Helper()
	code, _, err := invites.Create(context.Background(), e.pool, 24*time.Hour, "access test")
	if err != nil {
		e.t.Fatal(err)
	}
	jar, _ := cookiejar.New(nil)
	client := *e.srv.Client()
	client.Jar = jar
	c := &coachClient{t: e.t, srv: e.srv, client: &client, email: email}
	status, body := c.call(http.MethodPost, "/api/v1/auth/register",
		fmt.Sprintf(`{"inviteCode":%q,"email":%q,"password":"pw-123456","displayName":"Coach","boxName":"Box","defaultClassDurationMin":60}`, code, email))
	if status != http.StatusCreated {
		e.t.Fatalf("register %s: %d %s", email, status, body)
	}
	var out struct {
		Coach struct{ ID string } `json:"coach"`
	}
	_ = json.Unmarshal(body, &out)
	if out.Coach.ID == "" {
		e.t.Fatalf("register %s: no coach id in %s", email, body)
	}
	c.id = out.Coach.ID
	return c
}

func (c *coachClient) call(method, path, body string) (int, []byte) {
	c.t.Helper()
	var rd io.Reader
	if body != "" {
		rd = strings.NewReader(body)
	}
	req, err := http.NewRequest(method, c.srv.URL+path, rd)
	if err != nil {
		c.t.Fatal(err)
	}
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := c.client.Do(req)
	if err != nil {
		c.t.Fatalf("%s %s: %v", method, path, err)
	}
	defer resp.Body.Close()
	// An event stream that opened by mistake must not hang the test.
	if resp.Header.Get("Content-Type") == "text/event-stream" {
		return resp.StatusCode, []byte("text/event-stream")
	}
	out, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, out
}

// mustCall is call that fails the test on an unexpected status.
func (c *coachClient) mustCall(want int, method, path, body string) []byte {
	c.t.Helper()
	status, out := c.call(method, path, body)
	if status != want {
		c.t.Fatalf("%s %s as %s: want %d, got %d %s", method, path, c.email, want, status, out)
	}
	return out
}

func decode[T any](t *testing.T, raw []byte) T {
	t.Helper()
	var v T
	if err := json.Unmarshal(raw, &v); err != nil {
		t.Fatalf("decode %s: %v", raw, err)
	}
	return v
}

// waitSettled waits until no section of the plan is pending or running.
func (c *coachClient) waitSettled(planID string, revision int) map[string]interface{} {
	c.t.Helper()
	deadline := time.Now().Add(15 * time.Second)
	for {
		out := decode[struct {
			Plan map[string]interface{} `json:"plan"`
		}](c.t, c.mustCall(http.StatusOK, http.MethodGet, "/api/v1/plans/"+planID, ""))
		settled := store.RevisionOf(out.Plan) == revision
		for _, s := range out.Plan["sectionStatus"].(map[string]interface{}) {
			if st := s.(map[string]interface{})["state"]; st == "pending" || st == "running" {
				settled = false
			}
		}
		if settled {
			return out.Plan
		}
		if time.Now().After(deadline) {
			c.t.Fatalf("plan %s did not settle at revision %d: %v", planID, revision, out.Plan["sectionStatus"])
		}
		time.Sleep(100 * time.Millisecond)
	}
}

// alphaWorld gives Alpha one of everything Beta must not reach.
type alphaWorld struct {
	planID, keyID, shareCode, keySecret string
}

func (e *accessEnv) buildAlphaWorld() alphaWorld {
	t, a := e.t, e.alpha
	w := alphaWorld{keySecret: "AIza-alpha-only-" + uuid.NewString()}

	key := decode[struct {
		Key struct{ ID string } `json:"key"`
	}](t, a.mustCall(http.StatusCreated, http.MethodPost, "/api/v1/settings/keys", fmt.Sprintf(`{"provider":"gemini","apiKey":%q}`, w.keySecret)))
	w.keyID = key.Key.ID
	if w.keyID == "" {
		t.Fatal("no key id")
	}

	model := modelcatalog.Embedded().Default().ID
	a.mustCall(http.StatusOK, http.MethodPut, "/api/v1/settings/agents",
		fmt.Sprintf(`{"preferences":[{"agentRole":"warmup","provider":"gemini","modelIdentifier":%q}]}`, model))

	// A finished plan, as agents-python would have built it.
	raw, err := os.ReadFile(filepath.Join("..", "..", "..", "..", "schema", "examples", "plan", "valid", "2026-11-18-senior-two-injuries.json"))
	if err != nil {
		t.Fatal(err)
	}
	var doc map[string]interface{}
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatal(err)
	}
	w.planID = "pl_alpha_" + uuid.NewString()[:8]
	doc["planId"], doc["coachId"], doc["revision"] = w.planID, a.id, 1
	doc["createdAt"], doc["updatedAt"] = "2026-12-03T08:00:00.000Z", "2026-12-03T08:00:00.000Z"
	if err := e.ds.CreatePlan(context.Background(), doc); err != nil {
		t.Fatal(err)
	}
	if err := e.ds.SaveAgentRuns(context.Background(), &models.AgentRuns{PlanID: w.planID, CoachID: a.id, Revision: 1,
		Runs: []interface{}{map[string]interface{}{"agent": "WarmupAgent"}}}); err != nil {
		t.Fatal(err)
	}

	// Revision 2: a warm-up change (it fails at the stand-in agents);
	// revision 3: version 1 restored.
	a.mustCall(http.StatusAccepted, http.MethodPost, "/api/v1/plans/"+w.planID+"/sections/warmup/regenerate", `{"instruction":"Use bands"}`)
	a.waitSettled(w.planID, 2)
	a.mustCall(http.StatusOK, http.MethodPost, "/api/v1/plans/"+w.planID+"/revisions/1/restore", "")

	share := decode[struct {
		ShortCode string `json:"shortCode"`
	}](t, a.mustCall(http.StatusCreated, http.MethodPost, "/api/v1/plans/"+w.planID+"/share", `{"includeCoachNotes":true}`))
	w.shareCode = share.ShortCode
	if w.shareCode == "" {
		t.Fatal("no share code")
	}
	return w
}

// snapshot is what Alpha can see; Beta's calls must leave it unchanged.
func (e *accessEnv) alphaSnapshot(w alphaWorld) map[string]string {
	a := e.alpha
	out := map[string]string{}
	for name, path := range map[string]string{
		"me":        "/api/v1/auth/me",
		"keys":      "/api/v1/settings/keys",
		"agents":    "/api/v1/settings/agents",
		"runs":      "/api/v1/settings/runs",
		"plans":     "/api/v1/plans",
		"plan":      "/api/v1/plans/" + w.planID,
		"revisions": "/api/v1/plans/" + w.planID + "/revisions",
	} {
		out[name] = string(a.mustCall(http.StatusOK, http.MethodGet, path, ""))
	}
	return out
}

func TestAccess_AnotherCoachReachesNothing(t *testing.T) {
	e := newAccessEnv(t)
	w := e.buildAlphaWorld()
	b := e.beta
	before := e.alphaSnapshot(w)
	if !strings.Contains(before["plans"], w.planID) || !strings.Contains(before["keys"], w.keyID) ||
		!strings.Contains(before["runs"], w.planID) || strings.Count(before["revisions"], `"revision":`) != 3 {
		t.Fatalf("Alpha's world is not complete: %v", before)
	}
	// Beta has a key and a plan of their own, so their lists are not empty
	// by accident.
	b.mustCall(http.StatusCreated, http.MethodPost, "/api/v1/settings/keys", `{"provider":"gemini","apiKey":"AIza-beta-own-key-000000"}`)
	betaPlan := decode[struct {
		PlanID string `json:"planId"`
	}](t, b.mustCall(http.StatusAccepted, http.MethodPost, "/api/v1/plans", createBody("beta's class")))
	b.waitSettled(betaPlan.PlanID, 1)

	plan := "/api/v1/plans/" + w.planID
	// Every coach route, by its pattern, and what Beta does with it. Routes on
	// Alpha's records must answer 404, exactly as for a record that does not
	// exist, so Beta cannot even tell that it does.
	type check struct {
		method, path, body string
		want               int
	}
	cases := map[string][]check{
		"GET /api/v1/plans/{id}":                                {{"GET", plan, "", 404}},
		"DELETE /api/v1/plans/{id}":                             {{"DELETE", plan, "", 404}},
		"GET /api/v1/plans/{id}/events":                         {{"GET", plan + "/events", "", 404}},
		"POST /api/v1/plans/{id}/share":                         {{"POST", plan + "/share", `{"includeCoachNotes":true}`, 404}},
		"POST /api/v1/plans/{id}/sections/{section}/regenerate": {{"POST", plan + "/sections/warmup/regenerate", `{"instruction":"Make it longer"}`, 404}},
		"GET /api/v1/plans/{id}/revisions":                      {{"GET", plan + "/revisions", "", 404}},
		"GET /api/v1/plans/{id}/revisions/{n}": {
			{"GET", plan + "/revisions/1", "", 404},
			{"GET", plan + "/revisions/2", "", 404},
		},
		"POST /api/v1/plans/{id}/revisions/{n}/restore": {{"POST", plan + "/revisions/2/restore", "", 404}},
		"DELETE /api/v1/settings/keys/{id}":             {{"DELETE", "/api/v1/settings/keys/" + w.keyID, "", 404}},
		// The plan owner comes only from the session: a coachId in the
		// request is refused, not used.
		"POST /api/v1/plans": {{"POST", "/api/v1/plans", strings.TrimSuffix(createBody(""), "}") + fmt.Sprintf(`,"coachId":%q}`, e.alpha.id), 400}},
		// Routes on the caller's own records: Beta gets Beta's, checked below.
		"GET /api/v1/auth/me":         {{"GET", "/api/v1/auth/me", "", 200}},
		"PUT /api/v1/auth/profile":    {{"PUT", "/api/v1/auth/profile", `{"displayName":"Beta","boxName":"Beta Box","defaultClassDurationMin":45}`, 200}},
		"GET /api/v1/settings/keys":   {{"GET", "/api/v1/settings/keys", "", 200}},
		"POST /api/v1/settings/keys":  {{"POST", "/api/v1/settings/keys", `{"provider":"gemini","apiKey":"AIza-beta-second-key-0000"}`, 201}},
		"GET /api/v1/settings/models": {{"GET", "/api/v1/settings/models", "", 200}},
		"GET /api/v1/settings/agents": {{"GET", "/api/v1/settings/agents", "", 200}},
		"PUT /api/v1/settings/agents": {{"PUT", "/api/v1/settings/agents", `{"preferences":[{"agentRole":"warmup","provider":"gemini","modelIdentifier":""}]}`, 200}},
		"GET /api/v1/settings/runs":   {{"GET", "/api/v1/settings/runs", "", 200}},
		"GET /api/v1/plans":           {{"GET", "/api/v1/plans", "", 200}},
	}

	answers := map[string][]byte{}
	for _, rt := range coachRoutes(nil) {
		checks, ok := cases[rt.pattern]
		if !ok {
			t.Errorf("route %s has no cross-coach check: add one to this test", rt.pattern)
			continue
		}
		for _, c := range checks {
			status, body := b.call(c.method, c.path, c.body)
			if status != c.want {
				t.Errorf("%s %s as Beta: want %d, got %d %s", c.method, c.path, c.want, status, body)
			}
			if string(body) == "text/event-stream" {
				t.Errorf("%s: an event stream opened for Beta", c.path)
			}
			for _, secret := range []string{w.planID, w.keyID, w.keySecret, w.shareCode, e.alpha.id, e.alpha.email} {
				if c.want != 400 && strings.Contains(string(body), secret) {
					t.Errorf("%s %s as Beta: the answer names Alpha's %q: %s", c.method, c.path, secret, body)
				}
			}
			answers[rt.pattern] = body
		}
	}
	if len(cases) != len(coachRoutes(nil)) {
		t.Errorf("the test lists %d routes, the router has %d: remove the ones that are gone", len(cases), len(coachRoutes(nil)))
	}

	// Beta's own answers hold Beta's records only.
	if me := string(answers["GET /api/v1/auth/me"]); !strings.Contains(me, b.id) {
		t.Errorf("me: %s", me)
	}
	if plans := string(answers["GET /api/v1/plans"]); !strings.Contains(plans, betaPlan.PlanID) {
		t.Errorf("Beta's list must hold Beta's plan: %s", plans)
	}
	if keys := decode[struct {
		Keys []json.RawMessage `json:"keys"`
	}](t, answers["GET /api/v1/settings/keys"]); len(keys.Keys) != 1 {
		t.Errorf("Beta's keys: want Beta's one, got %d", len(keys.Keys))
	}
	if runs := string(answers["GET /api/v1/settings/runs"]); strings.Contains(runs, "WarmupAgent") {
		t.Errorf("Beta's runs: %s", runs)
	}

	// Alpha's records are exactly as they were.
	after := e.alphaSnapshot(w)
	for name, was := range before {
		if after[name] != was {
			t.Errorf("Alpha's %s changed after Beta's calls:\nbefore %s\nafter  %s", name, was, after[name])
		}
	}

	// Alpha's share link still works for anyone, and carries no private input.
	status, share := b.call(http.MethodGet, "/api/v1/share/"+w.shareCode, "")
	if status != http.StatusOK || strings.Contains(string(share), `"input"`) || strings.Contains(string(share), w.keySecret) {
		t.Errorf("public share: %d %s", status, share)
	}
}

func TestAccess_EveryCoachRouteNeedsASession(t *testing.T) {
	e := newAccessEnv(t)
	jar, _ := cookiejar.New(nil)
	client := *e.srv.Client()
	client.Jar = jar
	anon := &coachClient{t: t, srv: e.srv, client: &client, email: "nobody"}
	for _, rt := range coachRoutes(nil) {
		method, path, _ := strings.Cut(rt.pattern, " ")
		path = strings.NewReplacer("{id}", "x", "{section}", "warmup", "{n}", "1").Replace(path)
		if status, body := anon.call(method, path, "{}"); status != http.StatusUnauthorized {
			t.Errorf("%s without a session: want 401, got %d %s", rt.pattern, status, body)
		}
	}
	// A cookie signed with another secret is no session either.
	other, _ := auth.NewTokenManager("another-secret-that-is-32-characters!!")
	rec := httptest.NewRecorder()
	if err := other.StartSession(rec, e.alpha.id, e.alpha.email); err != nil {
		t.Fatal(err)
	}
	u, _ := url.Parse(e.srv.URL)
	jar.SetCookies(u, rec.Result().Cookies())
	if status, _ := anon.call(http.MethodGet, "/api/v1/plans", ""); status != http.StatusUnauthorized {
		t.Errorf("forged cookie: want 401, got %d", status)
	}
}

// createBody is a new-plan request with a 1x1 PNG.
func createBody(comment string) string {
	b, _ := json.Marshal(map[string]interface{}{
		"imageBase64":  "data:image/png;base64,iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR42mNkYPhfDwAChwGA60e6kgAAAABJRU5ErkJggg==",
		"comment":      comment,
		"classMinutes": 60,
	})
	return string(b)
}
