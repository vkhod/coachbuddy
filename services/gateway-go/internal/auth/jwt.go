package auth

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"golang.org/x/crypto/bcrypt"
)

type contextKey string

const CoachIDContextKey contextKey = "coachID"

type Claims struct {
	CoachID string `json:"coachId"`
	Email   string `json:"email"`
	jwt.RegisteredClaims
}

type TokenManager struct {
	secret []byte
}

// MinSecretLength is the minimum JWT signing secret length in bytes (HS256).
const MinSecretLength = 32

// NewTokenManager returns an error when the secret is missing or too short.
// There is deliberately no default secret.
func NewTokenManager(secret string) (*TokenManager, error) {
	secret = strings.TrimSpace(secret)
	if len(secret) < MinSecretLength {
		return nil, fmt.Errorf("JWT secret must be at least %d characters, got %d", MinSecretLength, len(secret))
	}
	return &TokenManager{secret: []byte(secret)}, nil
}

func HashPassword(password string) (string, error) {
	bytes, err := bcrypt.GenerateFromPassword([]byte(password), bcrypt.DefaultCost)
	return string(bytes), err
}

func CheckPassword(hash, password string) bool {
	return bcrypt.CompareHashAndPassword([]byte(hash), []byte(password)) == nil
}

func (tm *TokenManager) GenerateToken(coachID, email string) (string, error) {
	claims := &Claims{
		CoachID: coachID,
		Email:   email,
		RegisteredClaims: jwt.RegisteredClaims{
			ExpiresAt: jwt.NewNumericDate(time.Now().Add(SessionTTL)),
			IssuedAt:  jwt.NewNumericDate(time.Now()),
			Issuer:    "coachbuddy-gateway-go",
		},
	}
	token := jwt.NewWithClaims(jwt.SigningMethodHS256, claims)
	return token.SignedString(tm.secret)
}

func (tm *TokenManager) ValidateToken(tokenStr string) (*Claims, error) {
	token, err := jwt.ParseWithClaims(tokenStr, &Claims{}, func(token *jwt.Token) (interface{}, error) {
		if _, ok := token.Method.(*jwt.SigningMethodHMAC); !ok {
			return nil, errors.New("unexpected signing method")
		}
		return tm.secret, nil
	})
	if err != nil {
		return nil, err
	}
	if claims, ok := token.Claims.(*Claims); ok && token.Valid {
		return claims, nil
	}
	return nil, errors.New("invalid token claims")
}

// Middleware authenticates requests by the session cookie (SessionCookie) and
// nothing else: no Authorization header and no ?token= query since Phase 5
// step 3, so the token never reaches JavaScript, logs or browser history.
// Requests without a valid session are rejected with 401; there is no
// demo-coach fallback. A session older than RenewAfter gets a fresh cookie on
// the way through, so a coach who uses the app at least weekly stays signed in.
func (tm *TokenManager) Middleware() func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			cookie, err := r.Cookie(SessionCookie)
			if err != nil || cookie.Value == "" {
				unauthorized(w, "sign in required")
				return
			}
			claims, err := tm.ValidateToken(cookie.Value)
			if err != nil || claims.CoachID == "" {
				ClearSession(w)
				unauthorized(w, "session expired, sign in again")
				return
			}
			if claims.IssuedAt == nil || time.Since(claims.IssuedAt.Time) > RenewAfter {
				if err := tm.StartSession(w, claims.CoachID, claims.Email); err != nil {
					unauthorized(w, "session could not be renewed, sign in again")
					return
				}
			}
			ctx := context.WithValue(r.Context(), CoachIDContextKey, claims.CoachID)
			next.ServeHTTP(w, r.WithContext(ctx))
		})
	}
}

func unauthorized(w http.ResponseWriter, msg string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusUnauthorized)
	_, _ = fmt.Fprintf(w, `{"error":%q}`, msg)
}

// GetCoachID returns the authenticated coach ID, or "" when the request did not pass Middleware.
func GetCoachID(ctx context.Context) string {
	if v, ok := ctx.Value(CoachIDContextKey).(string); ok {
		return v
	}
	return ""
}
