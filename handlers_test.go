package main

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

const (
	testPassword = "correct horse battery staple"
)

func testPasswordHash() string {
	sum := sha256.Sum256([]byte(testPassword))
	return hex.EncodeToString(sum[:])
}

// newStubWise spins up an httptest server that imitates the Wise API.
func newStubWise(t *testing.T) *httptest.Server {
	t.Helper()
	mux := http.NewServeMux()
	mux.HandleFunc("/v2/profiles", func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer test-wise-token" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`[{"id":111,"type":"business"},{"id":222,"type":"personal"}]`))
	})
	mux.HandleFunc("/v4/profiles/222/balances", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("types") != "STANDARD" {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`[
			{"currency":"EUR","amount":{"value":1234.56,"currency":"EUR"}},
			{"currency":"CHF","amount":{"value":987.65,"currency":"CHF"}}
		]`))
	})
	return httptest.NewServer(mux)
}

func newTestServer(t *testing.T, wiseBase string) *Server {
	t.Helper()
	auth, err := NewAuthenticator(testPasswordHash(), "test-session-secret")
	if err != nil {
		t.Fatalf("NewAuthenticator: %v", err)
	}
	wise := NewWiseClient(wiseBase, "test-wise-token", "", 60*time.Second)
	srv, err := NewServer(auth, wise)
	if err != nil {
		t.Fatalf("NewServer: %v", err)
	}
	return srv
}

func TestHealthz(t *testing.T) {
	srv := newTestServer(t, "http://unused")
	req := httptest.NewRequest(http.MethodGet, "/healthz", nil)
	rec := httptest.NewRecorder()
	srv.mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("healthz status = %d, want 200", rec.Code)
	}
}

func TestAPIBalanceRejectsWithoutBearer(t *testing.T) {
	srv := newTestServer(t, "http://unused")
	req := httptest.NewRequest(http.MethodGet, "/api/balance", nil)
	rec := httptest.NewRecorder()
	srv.mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("no-bearer status = %d, want 401", rec.Code)
	}
}

func TestAPIBalanceRejectsWrongBearer(t *testing.T) {
	srv := newTestServer(t, "http://unused")
	req := httptest.NewRequest(http.MethodGet, "/api/balance", nil)
	req.Header.Set("Authorization", "Bearer deadbeef")
	rec := httptest.NewRecorder()
	srv.mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("wrong-bearer status = %d, want 401", rec.Code)
	}
}

func TestAPIBalanceReturnsStubbedBalances(t *testing.T) {
	stub := newStubWise(t)
	defer stub.Close()

	srv := newTestServer(t, stub.URL)
	req := httptest.NewRequest(http.MethodGet, "/api/balance", nil)
	req.Header.Set("Authorization", "Bearer "+testPasswordHash())
	rec := httptest.NewRecorder()
	srv.mux.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("valid-bearer status = %d, want 200 (body=%s)", rec.Code, rec.Body.String())
	}

	var got BalanceResult
	if err := json.NewDecoder(rec.Body).Decode(&got); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if len(got.Balances) != 2 {
		t.Fatalf("got %d balances, want 2", len(got.Balances))
	}
	// Balances are sorted by currency: CHF then EUR.
	if got.Balances[0].Currency != "CHF" || got.Balances[0].Amount != 987.65 {
		t.Errorf("balance[0] = %+v, want CHF 987.65", got.Balances[0])
	}
	if got.Balances[1].Currency != "EUR" || got.Balances[1].Amount != 1234.56 {
		t.Errorf("balance[1] = %+v, want EUR 1234.56", got.Balances[1])
	}
	if got.FetchedAt.IsZero() {
		t.Errorf("fetched_at is zero")
	}
}

func TestIndexRedirectsWithoutSession(t *testing.T) {
	srv := newTestServer(t, "http://unused")
	req := httptest.NewRequest(http.MethodGet, "/", nil)
	rec := httptest.NewRecorder()
	srv.mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("index status = %d, want 303 redirect", rec.Code)
	}
	if loc := rec.Header().Get("Location"); loc != "/login" {
		t.Fatalf("redirect location = %q, want /login", loc)
	}
}

func TestLoginFlowIssuesSession(t *testing.T) {
	stub := newStubWise(t)
	defer stub.Close()
	srv := newTestServer(t, stub.URL)

	// Wrong password rejected.
	form := strings.NewReader("password=wrong")
	req := httptest.NewRequest(http.MethodPost, "/login", form)
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	rec := httptest.NewRecorder()
	srv.mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("wrong password status = %d, want 401", rec.Code)
	}

	// Correct password issues a cookie and redirects.
	form = strings.NewReader("password=" + strings.ReplaceAll(testPassword, " ", "+"))
	req = httptest.NewRequest(http.MethodPost, "/login", form)
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	rec = httptest.NewRecorder()
	srv.mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("correct password status = %d, want 303", rec.Code)
	}
	cookies := rec.Result().Cookies()
	var session *http.Cookie
	for _, c := range cookies {
		if c.Name == sessionCookieName {
			session = c
		}
	}
	if session == nil {
		t.Fatalf("no session cookie set on login")
	}

	// The session cookie now grants access to the index page.
	req = httptest.NewRequest(http.MethodGet, "/", nil)
	req.AddCookie(session)
	rec = httptest.NewRecorder()
	srv.mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("index with session status = %d, want 200", rec.Code)
	}
	if !strings.Contains(rec.Body.String(), "EUR") {
		t.Errorf("index body missing EUR balance")
	}
}

func TestNewAuthenticatorRejectsBadHash(t *testing.T) {
	if _, err := NewAuthenticator("tooshort", "secret"); err == nil {
		t.Errorf("expected error for short hash")
	}
	if _, err := NewAuthenticator(testPasswordHash(), ""); err == nil {
		t.Errorf("expected error for empty session secret")
	}
}
