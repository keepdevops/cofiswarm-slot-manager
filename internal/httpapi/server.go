package httpapi

import (
	"encoding/json"
	"net/http"
	"os"
	"strings"
	"sync"

	"github.com/keepdevops/cofiswarm-slot-manager/internal/pressure"
)

type Server struct {
	mu         sync.RWMutex
	endpoints  []pressure.Endpoint
	CORSOrigin string // when set, sent as Access-Control-Allow-Origin on selected routes
	AuthToken  string // when set, /api/* requires Authorization: Bearer <token>
}

func New(path string) (*Server, error) {
	s := &Server{
		CORSOrigin: os.Getenv("SLOT_MANAGER_CORS_ORIGIN"),
		AuthToken:  os.Getenv("SLOT_MANAGER_TOKEN"),
	}
	if path != "" {
		if err := s.LoadEndpoints(path); err != nil {
			return nil, err
		}
	}
	return s, nil
}

func (s *Server) LoadEndpoints(path string) error {
	b, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	var cfg struct {
		Endpoints []pressure.Endpoint `json:"endpoints"`
	}
	if err := json.Unmarshal(b, &cfg); err != nil {
		return err
	}
	// Optional host override: a containerized deploy fronting host inference sets
	// COFISWARM_ENDPOINT_HOST=host.docker.internal so the roster resolves to the host without
	// editing the repo config (which stays 127.0.0.1 for host/native runs). Mirrors the
	// COFISWARM_AGENT_HOST override dispatch/modes use.
	if host := os.Getenv("COFISWARM_ENDPOINT_HOST"); host != "" {
		for i := range cfg.Endpoints {
			cfg.Endpoints[i].Host = host
		}
	}
	s.mu.Lock()
	s.endpoints = cfg.Endpoints
	s.mu.Unlock()
	return nil
}

// Endpoints returns a copy of the loaded endpoints (for the control loop).
func (s *Server) Endpoints() []pressure.Endpoint {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return append([]pressure.Endpoint(nil), s.endpoints...)
}

func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/healthz", func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("ok"))
	})
	mux.HandleFunc("/api/pressure", func(w http.ResponseWriter, _ *http.Request) {
		s.setCORS(w, true)
		s.mu.RLock()
		eps := append([]pressure.Endpoint(nil), s.endpoints...)
		s.mu.RUnlock()
		enc := json.NewEncoder(w)
		_ = enc.Encode(pressure.Snapshot(eps))
	})
	mux.HandleFunc("/api/pressure/evict", s.handleEvict)
	mux.HandleFunc("/v1/endpoints", func(w http.ResponseWriter, _ *http.Request) {
		s.mu.RLock()
		defer s.mu.RUnlock()
		_ = json.NewEncoder(w).Encode(map[string]any{"endpoints": s.endpoints})
	})
	var h http.Handler = mux
	if s.AuthToken != "" {
		h = requireBearer(s.AuthToken, mux)
	}
	return h
}

// setCORS sets Access-Control-Allow-Origin when SLOT_MANAGER_CORS_ORIGIN is configured.
// allowWildcard permits sending "*" when that is the configured value; evict passes false
// so a misconfigured wildcard never lands on the mutating route.
func (s *Server) setCORS(w http.ResponseWriter, allowWildcard bool) {
	origin := s.CORSOrigin
	if origin == "" {
		return
	}
	if origin == "*" && !allowWildcard {
		return
	}
	w.Header().Set("Access-Control-Allow-Origin", origin)
}

func requireBearer(token string, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/api/") {
			got := r.Header.Get("Authorization")
			if got != "Bearer "+token {
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(http.StatusUnauthorized)
				_ = json.NewEncoder(w).Encode(map[string]any{"ok": false, "error": "unauthorized"})
				return
			}
		}
		next.ServeHTTP(w, r)
	})
}
