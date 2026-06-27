package main

import (
	"context"
	"embed"
	"encoding/json"
	"errors"
	"html/template"
	"log"
	"net/http"
	"os"
	"time"
)

//go:embed templates/*.html
var templatesFS embed.FS

//go:embed static/*
var staticFS embed.FS

// Server wires the dependencies together.
type Server struct {
	auth  *Authenticator
	wise  *WiseClient
	tmpl  *template.Template
	mux   *http.ServeMux
}

func main() {
	cfg, err := loadConfig()
	if err != nil {
		log.Fatalf("config error: %v", err)
	}

	auth, err := NewAuthenticator(cfg.PasswordHash, cfg.SessionSecret)
	if err != nil {
		log.Fatalf("auth error: %v", err)
	}

	wise := NewWiseClient(cfg.WiseAPIBase, cfg.WiseToken, cfg.WiseProfileID, 60*time.Second)

	srv, err := NewServer(auth, wise)
	if err != nil {
		log.Fatalf("server error: %v", err)
	}

	addr := ":" + cfg.Port
	log.Printf("wise-balance listening on %s", addr)
	if err := http.ListenAndServe(addr, srv.mux); err != nil {
		log.Fatalf("listen error: %v", err)
	}
}

// config holds all environment-driven settings.
type config struct {
	Port          string
	PasswordHash  string
	SessionSecret string
	WiseToken     string
	WiseProfileID string
	WiseAPIBase   string
	BaseURL       string
}

func loadConfig() (config, error) {
	c := config{
		Port:          envOr("PORT", "8080"),
		PasswordHash:  os.Getenv("APP_PASSWORD_HASH"),
		SessionSecret: os.Getenv("SESSION_SECRET"),
		WiseToken:     os.Getenv("WISE_API_TOKEN"),
		WiseProfileID: os.Getenv("WISE_PROFILE_ID"),
		WiseAPIBase:   os.Getenv("WISE_API_BASE"),
		BaseURL:       os.Getenv("BASE_URL"),
	}
	if c.PasswordHash == "" {
		return c, errors.New("APP_PASSWORD_HASH is unset; refusing to start")
	}
	if c.SessionSecret == "" {
		return c, errors.New("SESSION_SECRET is unset; refusing to start")
	}
	return c, nil
}

func envOr(key, def string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return def
}

// NewServer constructs the server and registers routes.
func NewServer(auth *Authenticator, wise *WiseClient) (*Server, error) {
	tmpl, err := template.ParseFS(templatesFS, "templates/*.html")
	if err != nil {
		return nil, err
	}

	s := &Server{auth: auth, wise: wise, tmpl: tmpl, mux: http.NewServeMux()}

	s.mux.HandleFunc("/healthz", s.handleHealthz)
	s.mux.HandleFunc("/api/balance", s.handleAPIBalance)
	s.mux.HandleFunc("/login", s.handleLogin)
	s.mux.HandleFunc("/logout", s.handleLogout)
	s.mux.Handle("/static/", http.FileServer(http.FS(staticFS)))
	s.mux.HandleFunc("/", s.handleIndex)

	return s, nil
}

func (s *Server) handleHealthz(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "text/plain")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write([]byte("ok"))
}

// handleAPIBalance returns JSON balances; requires a valid bearer token.
func (s *Server) handleAPIBalance(w http.ResponseWriter, r *http.Request) {
	if !s.auth.APIBearerOK(r) {
		writeJSONError(w, http.StatusUnauthorized, "unauthorized")
		return
	}

	ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
	defer cancel()

	res, err := s.wise.Balances(ctx)
	if err != nil {
		status, msg := wiseErrorResponse(err)
		writeJSONError(w, status, msg)
		return
	}

	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	_ = json.NewEncoder(w).Encode(res)
}

// handleIndex serves the mobile-friendly balance page; session-gated.
func (s *Server) handleIndex(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path != "/" {
		http.NotFound(w, r)
		return
	}
	if !s.auth.SessionValid(r) {
		http.Redirect(w, r, "/login", http.StatusSeeOther)
		return
	}

	ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
	defer cancel()

	data := struct {
		Balances  []Balance
		FetchedAt string
		Error     string
	}{}

	res, err := s.wise.Balances(ctx)
	if err != nil {
		_, msg := wiseErrorResponse(err)
		data.Error = msg
	} else {
		data.Balances = res.Balances
		data.FetchedAt = res.FetchedAt.Format(time.RFC1123)
	}

	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	if err := s.tmpl.ExecuteTemplate(w, "index.html", data); err != nil {
		log.Printf("template error: %v", err)
	}
}

// handleLogin shows the form (GET) and validates the password (POST).
func (s *Server) handleLogin(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		if s.auth.SessionValid(r) {
			http.Redirect(w, r, "/", http.StatusSeeOther)
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		if err := s.tmpl.ExecuteTemplate(w, "login.html", struct{ Error string }{}); err != nil {
			log.Printf("template error: %v", err)
		}
	case http.MethodPost:
		if err := r.ParseForm(); err != nil {
			http.Error(w, "bad request", http.StatusBadRequest)
			return
		}
		password := r.PostFormValue("password")
		if !s.auth.CheckPlaintext(password) {
			w.WriteHeader(http.StatusUnauthorized)
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			_ = s.tmpl.ExecuteTemplate(w, "login.html", struct{ Error string }{Error: "Incorrect password."})
			return
		}
		s.auth.IssueSession(w, r)
		http.Redirect(w, r, "/", http.StatusSeeOther)
	default:
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
	}
}

func (s *Server) handleLogout(w http.ResponseWriter, r *http.Request) {
	s.auth.ClearSession(w)
	http.Redirect(w, r, "/login", http.StatusSeeOther)
}

// wiseErrorResponse maps a Wise client error to an HTTP status + safe message.
func wiseErrorResponse(err error) (int, string) {
	if errors.Is(err, ErrWiseUnauthorized) {
		return http.StatusBadGateway, "Wise rejected the API token. Check WISE_API_TOKEN."
	}
	return http.StatusBadGateway, "Could not reach Wise right now. Please try again shortly."
}

func writeJSONError(w http.ResponseWriter, status int, msg string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]string{"error": msg})
}
