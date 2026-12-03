package handlers

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func register(t *testing.T, api *APIHandler, body string) *httptest.ResponseRecorder {
	t.Helper()
	rr := httptest.NewRecorder()
	api.Register(rr, httptest.NewRequest(http.MethodPost, "/api/v1/auth/register", strings.NewReader(body)))
	return rr
}

func TestRegister_NeedsAnInviteCode(t *testing.T) {
	api, ds := newTestAPIHandler(t)
	ds.invites["7KQ2-M9XD-4TRB-HC0W"] = true

	for name, body := range map[string]string{
		"no field":    `{"email":"a@box.com","password":"pw-123456"}`,
		"blank field": `{"inviteCode":"  ","email":"a@box.com","password":"pw-123456"}`,
	} {
		rr := register(t, api, body)
		if rr.Code != http.StatusBadRequest || !strings.Contains(rr.Body.String(), "invite code is required") {
			t.Errorf("%s: want 400 asking for a code, got %d %s", name, rr.Code, rr.Body)
		}
	}
	if len(ds.coaches) != 0 {
		t.Errorf("no coach may be created without a code: %v", ds.coaches)
	}
}

func TestRegister_CodeIsSingleUse(t *testing.T) {
	api, ds := newTestAPIHandler(t)
	ds.invites["7KQ2-M9XD-4TRB-HC0W"] = true

	rr := register(t, api, `{"inviteCode":"7KQ2-M9XD-4TRB-HC0W","email":"a@box.com","password":"pw-123456"}`)
	if rr.Code != http.StatusCreated || !strings.Contains(rr.Body.String(), `"token"`) {
		t.Fatalf("first use: want 201 with a token, got %d %s", rr.Code, rr.Body)
	}
	rr = register(t, api, `{"inviteCode":"7KQ2-M9XD-4TRB-HC0W","email":"b@box.com","password":"pw-123456"}`)
	if rr.Code != http.StatusForbidden || !strings.Contains(rr.Body.String(), "already used or expired") {
		t.Fatalf("second use: want 403, got %d %s", rr.Code, rr.Body)
	}
	if rr := register(t, api, `{"inviteCode":"0000-0000-0000-0000","email":"c@box.com","password":"pw-123456"}`); rr.Code != http.StatusForbidden {
		t.Errorf("unknown code: want 403, got %d", rr.Code)
	}
}

func TestRegister_StorageErrorIs500(t *testing.T) {
	api, ds := newTestAPIHandler(t)
	ds.fail = errors.New("connection refused")
	rr := register(t, api, `{"inviteCode":"7KQ2-M9XD-4TRB-HC0W","email":"a@box.com","password":"pw-123456"}`)
	if rr.Code != http.StatusInternalServerError || strings.Contains(rr.Body.String(), "connection refused") {
		t.Errorf("want 500 without the database detail, got %d %s", rr.Code, rr.Body)
	}
}
