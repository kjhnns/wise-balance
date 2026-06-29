package main

import (
	"crypto/hmac"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"net/http"
	"strings"
	"time"
)

const (
	sessionCookieName = "wb_session"
	sessionTTL        = 30 * 24 * time.Hour
)

// Authenticator holds the single hashed app secret and the session signing key.
type Authenticator struct {
	passwordHash  string // lowercase hex sha256 of the app password
	sessionSecret []byte
}

// NewAuthenticator validates the configured hash. passwordHash must be a 64-char
// lowercase hex sha256. sessionSecret is used to sign session cookies.
func NewAuthenticator(passwordHash, sessionSecret string) (*Authenticator, error) {
	passwordHash = strings.ToLower(strings.TrimSpace(passwordHash))
	if len(passwordHash) != 64 {
		return nil, fmt.Errorf("APP_PASSWORD_HASH must be a 64-char hex sha256, got length %d", len(passwordHash))
	}
	if _, err := hex.DecodeString(passwordHash); err != nil {
		return nil, fmt.Errorf("APP_PASSWORD_HASH is not valid hex: %w", err)
	}
	if sessionSecret == "" {
		return nil, fmt.Errorf("SESSION_SECRET must be set")
	}
	return &Authenticator{
		passwordHash:  passwordHash,
		sessionSecret: []byte(sessionSecret),
	}, nil
}

// CheckPasswordHash compares a candidate hex sha256 against the stored hash in
// constant time. This is what the API bearer token path uses.
func (a *Authenticator) CheckPasswordHash(candidateHex string) bool {
	candidateHex = strings.ToLower(strings.TrimSpace(candidateHex))
	return subtle.ConstantTimeCompare([]byte(candidateHex), []byte(a.passwordHash)) == 1
}

// CheckPlaintext hashes a plaintext password and compares it in constant time.
// This is what the HTML login form uses.
func (a *Authenticator) CheckPlaintext(plaintext string) bool {
	sum := sha256.Sum256([]byte(plaintext))
	return a.CheckPasswordHash(hex.EncodeToString(sum[:]))
}

// APIBearerOK extracts the bearer token from an Authorization header and
// validates it against the stored password hash.
func (a *Authenticator) APIBearerOK(r *http.Request) bool {
	const prefix = "Bearer "
	h := r.Header.Get("Authorization")
	if !strings.HasPrefix(h, prefix) {
		return false
	}
	return a.CheckPasswordHash(strings.TrimPrefix(h, prefix))
}

// --- Session cookies (HMAC-signed) ---

// IssueSession sets a signed session cookie on the response.
func (a *Authenticator) IssueSession(w http.ResponseWriter, r *http.Request) {
	exp := time.Now().Add(sessionTTL).Unix()
	value := a.signSession(exp)
	http.SetCookie(w, &http.Cookie{
		Name:     sessionCookieName,
		Value:    value,
		Path:     "/",
		HttpOnly: true,
		Secure:   isTLS(r),
		SameSite: http.SameSiteLaxMode,
		Expires:  time.Unix(exp, 0),
		MaxAge:   int(sessionTTL.Seconds()),
	})
}

// ClearSession removes the session cookie.
func (a *Authenticator) ClearSession(w http.ResponseWriter) {
	http.SetCookie(w, &http.Cookie{
		Name:     sessionCookieName,
		Value:    "",
		Path:     "/",
		HttpOnly: true,
		MaxAge:   -1,
	})
}

// SessionValid reports whether the request carries a valid, unexpired session.
func (a *Authenticator) SessionValid(r *http.Request) bool {
	c, err := r.Cookie(sessionCookieName)
	if err != nil {
		return false
	}
	return a.verifySession(c.Value)
}

// signSession produces "<exp>.<base64(hmac)>".
func (a *Authenticator) signSession(exp int64) string {
	payload := fmt.Sprintf("%d", exp)
	mac := hmac.New(sha256.New, a.sessionSecret)
	mac.Write([]byte(payload))
	sig := base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
	return payload + "." + sig
}

func (a *Authenticator) verifySession(value string) bool {
	parts := strings.SplitN(value, ".", 2)
	if len(parts) != 2 {
		return false
	}
	payload, sig := parts[0], parts[1]

	mac := hmac.New(sha256.New, a.sessionSecret)
	mac.Write([]byte(payload))
	want := base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
	if subtle.ConstantTimeCompare([]byte(sig), []byte(want)) != 1 {
		return false
	}

	var exp int64
	if _, err := fmt.Sscanf(payload, "%d", &exp); err != nil {
		return false
	}
	return time.Now().Unix() < exp
}

func isTLS(r *http.Request) bool {
	if r.TLS != nil {
		return true
	}
	// Behind a reverse proxy (Caddy) terminating TLS.
	return strings.EqualFold(r.Header.Get("X-Forwarded-Proto"), "https")
}
