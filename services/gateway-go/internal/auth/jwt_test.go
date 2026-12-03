package auth

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"
)

func TestTokenManager_GenerateAndValidate(t *testing.T) {
	tm := mustTokenManager(t)
	token, err := tm.GenerateToken("coach-123", "coach@test.com")
	if err != nil {
		t.Fatalf("failed to generate token: %v", err)
	}

	claims, err := tm.ValidateToken(token)
	if err != nil {
		t.Fatalf("failed to validate token: %v", err)
	}
	if claims.CoachID != "coach-123" {
		t.Errorf("expected coachId 'coach-123', got %s", claims.CoachID)
	}
	if claims.Email != "coach@test.com" {
		t.Errorf("expected email 'coach@test.com', got %s", claims.Email)
	}
}

func TestTokenManager_Middleware_RejectsInvalidToken(t *testing.T) {
	tm := mustTokenManager(t)
	handler := tm.Middleware()(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))

	req := httptest.NewRequest("GET", "/api/v1/auth/me", nil)
	req.AddCookie(&http.Cookie{Name: SessionCookie, Value: "invalid-tampered-token"})
	rr := httptest.NewRecorder()

	handler.ServeHTTP(rr, req)

	if rr.Code != http.StatusUnauthorized {
		t.Errorf("expected status 401 Unauthorized for bad token, got %d", rr.Code)
	}
	// The bad cookie is cleared, so the browser stops sending it.
	if c := cookieFrom(rr); c == nil || c.MaxAge >= 0 {
		t.Errorf("a bad session cookie should be cleared, got %+v", c)
	}
}

func TestTokenManager_Middleware_RejectsMissingToken(t *testing.T) {
	tm := mustTokenManager(t)
	called := false
	handler := tm.Middleware()(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		called = true
		w.WriteHeader(http.StatusOK)
	}))

	req := httptest.NewRequest("GET", "/api/v1/auth/me", nil)
	rr := httptest.NewRecorder()
	handler.ServeHTTP(rr, req)

	if rr.Code != http.StatusUnauthorized {
		t.Errorf("expected 401 without a token, got %d", rr.Code)
	}
	if called {
		t.Error("handler must not run without a token")
	}
}

func TestNewTokenManager_RejectsMissingOrShortSecret(t *testing.T) {
	for _, secret := range []string{"", "   ", "too-short-secret"} {
		if _, err := NewTokenManager(secret); err == nil {
			t.Errorf("expected an error for secret %q", secret)
		}
	}
}

func mustTokenManager(t *testing.T) *TokenManager {
	t.Helper()
	tm, err := NewTokenManager("test-secret-key-32-chars-long-12345")
	if err != nil {
		t.Fatalf("NewTokenManager: %v", err)
	}
	return tm
}

func cookieFrom(rr *httptest.ResponseRecorder) *http.Cookie {
	for _, c := range rr.Result().Cookies() {
		if c.Name == SessionCookie {
			return c
		}
	}
	return nil
}

func TestStartSession_CookieAttributes(t *testing.T) {
	tm := mustTokenManager(t)
	rr := httptest.NewRecorder()
	if err := tm.StartSession(rr, "coach-1", "c@box.com"); err != nil {
		t.Fatal(err)
	}
	c := cookieFrom(rr)
	if c == nil {
		t.Fatal("no session cookie set")
	}
	if !c.HttpOnly || !c.Secure || c.SameSite != http.SameSiteStrictMode || c.Path != "/" || c.Domain != "" {
		t.Errorf("cookie must be HttpOnly, Secure, SameSite=Strict, Path=/ and host-only: %+v", c)
	}
	if c.MaxAge != int(SessionTTL.Seconds()) {
		t.Errorf("MaxAge %d, want %d", c.MaxAge, int(SessionTTL.Seconds()))
	}
	if claims, err := tm.ValidateToken(c.Value); err != nil || claims.CoachID != "coach-1" {
		t.Errorf("cookie value is not a valid token: %v, %v", claims, err)
	}
}

// The old ways of sending the token are refused since Phase 5 step 3.
func TestMiddleware_CookieOnly(t *testing.T) {
	tm := mustTokenManager(t)
	token, _ := tm.GenerateToken("coach-1", "c@box.com")
	var got string
	handler := tm.Middleware()(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got = GetCoachID(r.Context())
	}))

	bearer := httptest.NewRequest("GET", "/api/v1/auth/me", nil)
	bearer.Header.Set("Authorization", "Bearer "+token)
	query := httptest.NewRequest("GET", "/api/v1/plans/p/events?token="+token, nil)
	for name, req := range map[string]*http.Request{"bearer header": bearer, "token query": query} {
		rr := httptest.NewRecorder()
		handler.ServeHTTP(rr, req)
		if rr.Code != http.StatusUnauthorized {
			t.Errorf("%s: want 401, got %d", name, rr.Code)
		}
	}

	req := httptest.NewRequest("GET", "/api/v1/auth/me", nil)
	req.AddCookie(&http.Cookie{Name: SessionCookie, Value: token})
	rr := httptest.NewRecorder()
	handler.ServeHTTP(rr, req)
	if rr.Code != http.StatusOK || got != "coach-1" {
		t.Fatalf("cookie: want 200 for coach-1, got %d %q", rr.Code, got)
	}
	if cookieFrom(rr) != nil {
		t.Error("a fresh session must not be renewed on every request")
	}
}

func TestMiddleware_RenewsAnOldSession(t *testing.T) {
	tm := mustTokenManager(t)
	old := jwt.NewWithClaims(jwt.SigningMethodHS256, &Claims{
		CoachID: "coach-1",
		Email:   "c@box.com",
		RegisteredClaims: jwt.RegisteredClaims{
			IssuedAt:  jwt.NewNumericDate(time.Now().Add(-RenewAfter - time.Minute)),
			ExpiresAt: jwt.NewNumericDate(time.Now().Add(time.Hour)),
		},
	})
	token, err := old.SignedString(tm.secret)
	if err != nil {
		t.Fatal(err)
	}
	handler := tm.Middleware()(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	req := httptest.NewRequest("GET", "/api/v1/auth/me", nil)
	req.AddCookie(&http.Cookie{Name: SessionCookie, Value: token})
	rr := httptest.NewRecorder()
	handler.ServeHTTP(rr, req)
	c := cookieFrom(rr)
	if rr.Code != http.StatusOK || c == nil || c.Value == token || c.MaxAge != int(SessionTTL.Seconds()) {
		t.Fatalf("want 200 with a renewed cookie, got %d %+v", rr.Code, c)
	}
	claims, err := tm.ValidateToken(c.Value)
	if err != nil || time.Until(claims.ExpiresAt.Time) < SessionTTL-time.Minute {
		t.Errorf("renewed token should last a full SessionTTL: %v, %v", claims, err)
	}

	// An expired token is refused, not renewed.
	expired := jwt.NewWithClaims(jwt.SigningMethodHS256, &Claims{
		CoachID: "coach-1",
		RegisteredClaims: jwt.RegisteredClaims{
			IssuedAt:  jwt.NewNumericDate(time.Now().Add(-8 * 24 * time.Hour)),
			ExpiresAt: jwt.NewNumericDate(time.Now().Add(-time.Hour)),
		},
	})
	token, _ = expired.SignedString(tm.secret)
	req = httptest.NewRequest("GET", "/api/v1/auth/me", nil)
	req.AddCookie(&http.Cookie{Name: SessionCookie, Value: token})
	rr = httptest.NewRecorder()
	handler.ServeHTTP(rr, req)
	if rr.Code != http.StatusUnauthorized {
		t.Errorf("expired: want 401, got %d", rr.Code)
	}
}
