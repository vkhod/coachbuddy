package auth

import (
	"net/http"
	"time"
)

const (
	// SessionCookie holds the signed session token (Phase 5 step 3). The
	// __Host- prefix makes the browser refuse it unless it is Secure, has
	// Path=/ and no Domain, so another site or subdomain cannot set or
	// overwrite it. Browsers treat http://localhost as secure, so local
	// development keeps the same cookie (Safari on iOS does not; iPhone
	// checks wait for HTTPS on staging).
	SessionCookie = "__Host-cb_session"
	// SessionTTL is how long a session lasts without use.
	SessionTTL = 7 * 24 * time.Hour
	// RenewAfter is the age after which a request renews the session.
	RenewAfter = 24 * time.Hour
)

// StartSession signs a token for the coach and sets it as the session cookie:
// HttpOnly (JavaScript cannot read it), Secure, SameSite=Strict (not sent with
// requests started from another site, which also blocks cross-site request
// forgery).
func (tm *TokenManager) StartSession(w http.ResponseWriter, coachID, email string) error {
	token, err := tm.GenerateToken(coachID, email)
	if err != nil {
		return err
	}
	http.SetCookie(w, &http.Cookie{
		Name:     SessionCookie,
		Value:    token,
		Path:     "/",
		MaxAge:   int(SessionTTL.Seconds()),
		HttpOnly: true,
		Secure:   true,
		SameSite: http.SameSiteStrictMode,
	})
	return nil
}

// ClearSession tells the browser to drop the session cookie.
func ClearSession(w http.ResponseWriter) {
	http.SetCookie(w, &http.Cookie{
		Name:     SessionCookie,
		Value:    "",
		Path:     "/",
		MaxAge:   -1,
		HttpOnly: true,
		Secure:   true,
		SameSite: http.SameSiteStrictMode,
	})
}
