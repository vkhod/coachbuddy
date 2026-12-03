package handlers

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
)

func TestLentKey_NewPlansCountedUpToTheCap(t *testing.T) {
	api, ds := newTestAPIHandler(t)
	api.AgentsServiceURL = agentsByPath(t, warmupChanged).URL
	ds.lentOn, ds.lentCap = true, 2

	for i := 1; i <= 2; i++ {
		if rr, _ := startPlan(t, api, "coach-alpha", createBody("")); rr.Code != http.StatusAccepted {
			t.Fatalf("plan %d: want 202, got %d %s", i, rr.Code, rr.Body)
		}
	}
	api.jobs.Wait()
	rr, _ := startPlan(t, api, "coach-alpha", createBody(""))
	if rr.Code != http.StatusTooManyRequests ||
		!strings.Contains(rr.Body.String(), "You have used all 2 plans this month on the shared key") ||
		!strings.Contains(rr.Body.String(), "wait until 1 January") {
		t.Fatalf("at the cap: want 429 with the message, got %d %s", rr.Code, rr.Body)
	}
	if len(ds.plans) != 2 || ds.lentUsed["coach-alpha"] != 2 {
		t.Errorf("at the cap nothing is saved: %d plans, %d used", len(ds.plans), ds.lentUsed["coach-alpha"])
	}
	// Another coach has their own count.
	if rr, _ := startPlan(t, api, "coach-beta", createBody("")); rr.Code != http.StatusAccepted {
		t.Errorf("other coach: want 202, got %d", rr.Code)
	}
	api.jobs.Wait()
}

func TestLentKey_ChangesAreNotCounted(t *testing.T) {
	api, ds := newTestAPIHandler(t)
	api.AgentsServiceURL = agentsByPath(t, warmupChanged).URL
	ds.lentOn, ds.lentCap = true, 1
	id := builtPlan(t, api)
	if ds.lentUsed["coach-alpha"] != 1 {
		t.Fatalf("the new plan should count: %d", ds.lentUsed["coach-alpha"])
	}
	// At the cap, a change to an existing plan still goes ahead.
	if rr := regenerate(api, "coach-alpha", id, "warmup", `{"instruction":"Use bands"}`); rr.Code != http.StatusAccepted {
		t.Fatalf("change at the cap: want 202, got %d %s", rr.Code, rr.Body)
	}
	api.jobs.Wait()
	if ds.lentUsed["coach-alpha"] != 1 {
		t.Errorf("a change must not count: %d", ds.lentUsed["coach-alpha"])
	}
}

func TestLentKey_GivenBackWhenThePlanCannotStart(t *testing.T) {
	api, ds := newTestAPIHandler(t)
	ds.lentOn, ds.lentCap = true, 1
	ds.createPlanErr = errDBDown
	if rr, _ := startPlan(t, api, "coach-alpha", createBody("")); rr.Code != http.StatusInternalServerError {
		t.Fatalf("want 500, got %d", rr.Code)
	}
	if ds.lentUsed["coach-alpha"] != 0 {
		t.Errorf("the place must be given back: used %d", ds.lentUsed["coach-alpha"])
	}
}

func TestListKeys_LentStatus(t *testing.T) {
	read := func(api *APIHandler) map[string]json.RawMessage {
		rr := call(api, api.ListKeys, http.MethodGet, "/api/v1/settings/keys", "coach-alpha", "", nil, "")
		if rr.Code != http.StatusOK {
			t.Fatalf("list keys: %d %s", rr.Code, rr.Body)
		}
		var out map[string]json.RawMessage
		_ = json.Unmarshal(rr.Body.Bytes(), &out)
		return out
	}
	api, ds := newTestAPIHandler(t)
	if got := string(read(api)["lentKey"]); got != "null" {
		t.Errorf("no lent key: want null, got %s", got)
	}
	ds.lentOn, ds.lentCap = true, 30
	ds.lentUsed["coach-alpha"] = 12
	got := string(read(api)["lentKey"])
	for _, want := range []string{`"used":12`, `"monthlyPlans":30`, `"resetsOn":"2027-01-01"`, `"inUse":true`, `"providerLabel":"Google Gemini"`} {
		if !strings.Contains(got, want) {
			t.Errorf("lentKey %s: missing %s", got, want)
		}
	}
	if strings.Contains(strings.ToLower(got), "apikey") || strings.Contains(got, "AIza") {
		t.Errorf("the lent key itself must never be sent: %s", got)
	}
	ds.savedKeys["openai"] = "sk-own"
	if got := string(read(api)["lentKey"]); !strings.Contains(got, `"inUse":false`) {
		t.Errorf("with a key of their own, inUse must be false: %s", got)
	}
}
