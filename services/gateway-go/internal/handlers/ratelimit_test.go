package handlers

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"
)

func login(api *APIHandler, remote, body string) *httptest.ResponseRecorder {
	rr := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/api/v1/auth/login", strings.NewReader(body))
	req.RemoteAddr = remote
	api.Login(rr, req)
	return rr
}

const (
	wrongPassword = `{"email":"dana@box.com","password":"wrong-one"}`
	rightPassword = `{"email":"dana@box.com","password":"pw-123456"}`
)

func TestLogin_TenFailuresPerAddressThen429(t *testing.T) {
	api, ds := newTestAPIHandler(t)
	ds.passwords["dana@box.com"] = "pw-123456"

	for i := 1; i <= loginLimit.max; i++ {
		if rr := login(api, "203.0.113.7:5000", wrongPassword); rr.Code != http.StatusUnauthorized {
			t.Fatalf("attempt %d: want 401, got %d %s", i, rr.Code, rr.Body)
		}
	}
	// The eleventh is refused before the password is checked, even the right one.
	rr := login(api, "203.0.113.7:5001", rightPassword)
	if rr.Code != http.StatusTooManyRequests ||
		!strings.Contains(rr.Body.String(), "Too many failed sign-in attempts from this network. Try again in 15 minutes.") {
		t.Fatalf("over the limit: want 429 with the message, got %d %s", rr.Code, rr.Body)
	}
	if secs, _ := strconv.Atoi(rr.Header().Get("Retry-After")); secs < 899 || secs > 900 {
		t.Errorf("Retry-After: want about 900 s, got %q", rr.Header().Get("Retry-After"))
	}
	if hasSessionCookie(rr) {
		t.Error("no session over the limit")
	}
	// Another address is not affected.
	if rr := login(api, "198.51.100.1:5000", rightPassword); rr.Code != http.StatusOK {
		t.Errorf("other address: want 200, got %d %s", rr.Code, rr.Body)
	}
}

func TestLogin_SuccessIsNotCounted(t *testing.T) {
	api, ds := newTestAPIHandler(t)
	ds.passwords["dana@box.com"] = "pw-123456"
	for i := 0; i < loginLimit.max+5; i++ {
		if rr := login(api, "203.0.113.7:5000", rightPassword); rr.Code != http.StatusOK {
			t.Fatalf("sign-in %d: want 200, got %d %s", i+1, rr.Code, rr.Body)
		}
	}
	if n := ds.rateCount("login", "203.0.113.7"); n != 0 {
		t.Errorf("successful sign-ins must not count: %d", n)
	}
	// Nor a request that is not a sign-in attempt, nor a database error.
	login(api, "203.0.113.7:5000", `not json`)
	ds.fail = errDBDown
	if rr := login(api, "203.0.113.7:5000", wrongPassword); rr.Code != http.StatusInternalServerError {
		t.Fatalf("database down: want 500, got %d", rr.Code)
	}
	if n := ds.rateCount("login", "203.0.113.7"); n != 0 {
		t.Errorf("bad input and errors must not count: %d", n)
	}
}

func TestLogin_UsesClientIPWhenSet(t *testing.T) {
	api, ds := newTestAPIHandler(t)
	ds.passwords["dana@box.com"] = "pw-123456"
	api.ClientIP = func(r *http.Request) string { return r.Header.Get("X-Test-Client") }
	req := func(client string) *httptest.ResponseRecorder {
		rr := httptest.NewRecorder()
		r := httptest.NewRequest(http.MethodPost, "/api/v1/auth/login", strings.NewReader(wrongPassword))
		r.Header.Set("X-Test-Client", client)
		api.Login(rr, r)
		return rr
	}
	req("198.51.100.1")
	req("198.51.100.2")
	if ds.rateCount("login", "198.51.100.1") != 1 || ds.rateCount("login", "198.51.100.2") != 1 {
		t.Errorf("each client counted on its own: %v", ds.rateSlots)
	}
}

func TestLogin_RedisDownIs503(t *testing.T) {
	api, ds := newTestAPIHandler(t)
	ds.passwords["dana@box.com"] = "pw-123456"
	ds.rateErr = errors.New("redis: connection refused")
	rr := login(api, "203.0.113.7:5000", rightPassword)
	if rr.Code != http.StatusServiceUnavailable || hasSessionCookie(rr) {
		t.Fatalf("want 503 and no session, got %d %s", rr.Code, rr.Body)
	}
	if strings.Contains(rr.Body.String(), "connection refused") {
		t.Errorf("the reason stays in the log: %s", rr.Body)
	}
}

func TestRegister_BadInviteCodesCountAsFailedSignIns(t *testing.T) {
	api, ds := newTestAPIHandler(t)
	ds.invites["7KQ2-M9XD-4TRB-HC0W"] = true
	for i := 0; i < loginLimit.max; i++ {
		if rr := register(t, api, `{"inviteCode":"AAAA-BBBB-CCCC-DDDD","email":"a@box.com","password":"pw-123456"}`); rr.Code != http.StatusForbidden {
			t.Fatalf("bad code %d: want 403, got %d", i+1, rr.Code)
		}
	}
	rr := register(t, api, `{"inviteCode":"7KQ2-M9XD-4TRB-HC0W","email":"a@box.com","password":"pw-123456"}`)
	if rr.Code != http.StatusTooManyRequests {
		t.Fatalf("over the limit: want 429, got %d %s", rr.Code, rr.Body)
	}
	if !ds.invites["7KQ2-M9XD-4TRB-HC0W"] {
		t.Error("the good code must stay open")
	}
}

func TestRegister_GoodCodeIsNotCounted(t *testing.T) {
	api, ds := newTestAPIHandler(t)
	ds.invites["7KQ2-M9XD-4TRB-HC0W"] = true
	if rr := register(t, api, `{"inviteCode":"7KQ2-M9XD-4TRB-HC0W","email":"a@box.com","password":"pw-123456"}`); rr.Code != http.StatusCreated {
		t.Fatalf("want 201, got %d %s", rr.Code, rr.Body)
	}
	if n := ds.rateCount("login", "192.0.2.1"); n != 0 {
		t.Errorf("a sign-up must not count: %d", n)
	}
}

func TestBuilds_TwentyPerCoachPerHourCountingChanges(t *testing.T) {
	api, ds := newTestAPIHandler(t)
	api.AgentsServiceURL = agentsByPath(t, warmupChanged).URL

	// One plan and 19 changes to it: 20 builds.
	id := builtPlan(t, api)
	for i := 2; i <= buildLimit.max; i++ {
		if rr := regenerate(api, "coach-alpha", id, "warmup", `{"instruction":"Use bands"}`); rr.Code != http.StatusAccepted {
			t.Fatalf("change %d: want 202, got %d %s", i, rr.Code, rr.Body)
		}
		api.jobs.Wait()
	}
	rr := regenerate(api, "coach-alpha", id, "warmup", `{"instruction":"Use bands"}`)
	if rr.Code != http.StatusTooManyRequests ||
		!strings.Contains(rr.Body.String(), "You have built or changed 20 plans in the last hour, the most allowed. Try again in 60 minutes.") {
		t.Fatalf("21st change: want 429 with the message, got %d %s", rr.Code, rr.Body)
	}
	if rr.Header().Get("Retry-After") == "" {
		t.Error("Retry-After missing")
	}
	plansBefore := len(ds.plans)
	if rr, _ := startPlan(t, api, "coach-alpha", createBody("")); rr.Code != http.StatusTooManyRequests {
		t.Fatalf("new plan over the limit: want 429, got %d", rr.Code)
	}
	if len(ds.plans) != plansBefore {
		t.Error("nothing is saved over the limit")
	}
	// Restoring a version calls no model and still works.
	if rr := restore(api, "coach-alpha", id, "1"); rr.Code != http.StatusOK {
		t.Errorf("restore over the limit: want 200, got %d %s", rr.Code, rr.Body)
	}
	// Another coach has their own hour.
	if rr, _ := startPlan(t, api, "coach-beta", createBody("")); rr.Code != http.StatusAccepted {
		t.Errorf("other coach: want 202, got %d", rr.Code)
	}
	api.jobs.Wait()
}

func TestBuilds_WindowSlides(t *testing.T) {
	api, ds := newTestAPIHandler(t)
	// 20 builds counted 59 and 30 minutes ago: the next place frees up when
	// the oldest leaves the hour.
	now := time.Now()
	for i := 0; i < buildLimit.max; i++ {
		at := now.Add(-30 * time.Minute)
		if i == 0 {
			at = now.Add(-59 * time.Minute)
		}
		if _, _, err := ds.TakeRateSlot(t.Context(), "build", "coach-alpha", buildLimit.max, buildLimit.window, at); err != nil {
			t.Fatal(err)
		}
	}
	rr, _ := startPlan(t, api, "coach-alpha", createBody(""))
	if rr.Code != http.StatusTooManyRequests || !strings.Contains(rr.Body.String(), "Try again in 1 minute.") {
		t.Fatalf("want 429 with 1 minute, got %d %s", rr.Code, rr.Body)
	}
	if secs, _ := strconv.Atoi(rr.Header().Get("Retry-After")); secs < 1 || secs > 60 {
		t.Errorf("Retry-After: want at most 60 s, got %q", rr.Header().Get("Retry-After"))
	}
}

func TestBuilds_GivenBackWhenNothingStarts(t *testing.T) {
	api, ds := newTestAPIHandler(t)

	// The lent key's monthly cap refuses the plan: the hour's place is given back.
	ds.lentOn, ds.lentCap = true, 0
	if rr, _ := startPlan(t, api, "coach-alpha", createBody("")); rr.Code != http.StatusTooManyRequests {
		t.Fatalf("lent cap: want 429, got %d", rr.Code)
	}
	// A database error while saving: given back too.
	ds.lentOn = false
	ds.createPlanErr = errDBDown
	if rr, _ := startPlan(t, api, "coach-alpha", createBody("")); rr.Code != http.StatusInternalServerError {
		t.Fatalf("database down: want 500, got %d", rr.Code)
	}
	// Bad input is refused before anything is counted.
	if rr, _ := startPlan(t, api, "coach-alpha", `{"imageBase64":"nope"}`); rr.Code != http.StatusBadRequest {
		t.Fatalf("bad input: want 400, got %d", rr.Code)
	}
	if n := ds.rateCount("build", "coach-alpha"); n != 0 {
		t.Errorf("nothing started, nothing counted: %d", n)
	}
}

func TestBuilds_RedisDownIs503AndStartsNothing(t *testing.T) {
	api, ds := newTestAPIHandler(t)
	ds.rateErr = errors.New("redis: connection refused")
	if rr, _ := startPlan(t, api, "coach-alpha", createBody("")); rr.Code != http.StatusServiceUnavailable {
		t.Fatalf("want 503, got %d %s", rr.Code, rr.Body)
	}
	if len(ds.plans) != 0 {
		t.Error("nothing is saved")
	}
}
