package security

import (
	"crypto/subtle"
	"encoding/base64"
	"fmt"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"

	"linkdeck/internal/crypto"
)

const SessionCookieName = "linkdeck_session"

// AuthManager handles optional single-admin authentication via signed HttpOnly cookie or Bearer token.
type AuthManager struct {
	password string
	box      *crypto.Box
}

// NewAuthManager constructs an AuthManager. If password is empty, auth operates in local-private mode.
func NewAuthManager(password string, box *crypto.Box) *AuthManager {
	return &AuthManager{
		password: strings.TrimSpace(password),
		box:      box,
	}
}

// Enabled reports whether password authentication is enforced.
func (a *AuthManager) Enabled() bool {
	return a.password != ""
}

// VerifyPassword checks password in constant time.
func (a *AuthManager) VerifyPassword(candidate string) bool {
	if !a.Enabled() {
		return true
	}
	return subtle.ConstantTimeCompare([]byte(candidate), []byte(a.password)) == 1
}

// IssueCookie sets an HttpOnly, SameSite=Strict session cookie valid for 7 days.
func (a *AuthManager) IssueCookie(w http.ResponseWriter, r *http.Request) {
	exp := time.Now().UTC().Add(7 * 24 * time.Hour).Unix()
	payload := fmt.Sprintf("admin:%d", exp)
	sig := a.box.SignSession(payload)
	val := base64.RawURLEncoding.EncodeToString([]byte(payload + "|" + sig))

	http.SetCookie(w, &http.Cookie{
		Name:     SessionCookieName,
		Value:    val,
		Path:     "/",
		HttpOnly: true,
		SameSite: http.SameSiteStrictMode,
		Secure:   r.TLS != nil || strings.EqualFold(r.Header.Get("X-Forwarded-Proto"), "https"),
		MaxAge:   7 * 24 * 3600,
	})
}

// ClearCookie removes the admin session cookie.
func (a *AuthManager) ClearCookie(w http.ResponseWriter) {
	http.SetCookie(w, &http.Cookie{
		Name:     SessionCookieName,
		Value:    "",
		Path:     "/",
		HttpOnly: true,
		SameSite: http.SameSiteStrictMode,
		MaxAge:   -1,
	})
}

// IsAuthenticated verifies either Bearer password or valid signed session cookie.
func (a *AuthManager) IsAuthenticated(r *http.Request) bool {
	if !a.Enabled() {
		return true
	}
	// Check Authorization: Bearer <password> for scripted admin API use
	if authz := r.Header.Get("Authorization"); strings.HasPrefix(authz, "Bearer ") {
		token := strings.TrimSpace(strings.TrimPrefix(authz, "Bearer "))
		if a.VerifyPassword(token) {
			return true
		}
	}
	c, err := r.Cookie(SessionCookieName)
	if err != nil || c.Value == "" {
		return false
	}
	raw, err := base64.RawURLEncoding.DecodeString(c.Value)
	if err != nil {
		return false
	}
	parts := strings.SplitN(string(raw), "|", 2)
	if len(parts) != 2 {
		return false
	}
	payload, sig := parts[0], parts[1]
	if !a.box.VerifySession(payload, sig) {
		return false
	}
	pParts := strings.SplitN(payload, ":", 2)
	if len(pParts) != 2 {
		return false
	}
	exp, err := strconv.ParseInt(pParts[1], 10, 64)
	if err != nil || time.Now().UTC().Unix() > exp {
		return false
	}
	return true
}

// Middleware protects admin API routes when authentication is enabled.
func (a *AuthManager) Middleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !a.IsAuthenticated(r) {
			w.Header().Set("Content-Type", "application/json; charset=utf-8")
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = w.Write([]byte(`{"error":"unauthorized","message":"请先登录管理台"}`))
			return
		}
		next.ServeHTTP(w, r)
	})
}

var pullTokenPathRe = regexp.MustCompile(`^/s/[^/]+/`)

// RedactPath strips private pull tokens from URL paths before writing access logs.
func RedactPath(path string) string {
	return pullTokenPathRe.ReplaceAllString(path, "/s/[REDACTED]/")
}
