package httpapi

import (
	"encoding/json"
	"errors"
	"log"
	"net/http"
	"strings"

	"github.com/keepdevops/cofiswarm-slot-manager/internal/evict"
	"github.com/keepdevops/cofiswarm-slot-manager/internal/pressure"
)

// eraseFn is evict.EndpointKV; a variable so tests can stand in for llama servers.
var eraseFn = evict.EndpointKV

// handleEvict erases KV slots on the llama endpoints (all, or {"endpoint_id": "..."}) and
// reports what it actually did. It replaces a stub that answered "accepted" without acting.
//
//	200 {"ok", "cleared", "endpoints", "skipped", "unreachable"}   at least one slot erased
//	404 unknown endpoint_id · 502 every erase failed · 503 nothing could be evicted · 405 non-POST
func (s *Server) handleEvict(w http.ResponseWriter, r *http.Request) {
	s.setCORS(w, false) // never wildcard on evict; only an explicitly configured origin
	w.Header().Set("Content-Type", "application/json")
	if r.Method != http.MethodPost {
		writeEvictErr(w, http.StatusMethodNotAllowed, errors.New("POST only"), nil)
		return
	}
	var req struct {
		EndpointID string `json:"endpoint_id"`
	}
	if r.ContentLength != 0 {
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<16)).Decode(&req); err != nil {
			writeEvictErr(w, http.StatusBadRequest, errors.New("body must be {\"endpoint_id\": ...} or empty"), nil)
			return
		}
	}
	s.mu.RLock()
	eps := append([]pressure.Endpoint(nil), s.endpoints...)
	s.mu.RUnlock()
	if req.EndpointID != "" && !hasEndpoint(eps, req.EndpointID) {
		writeEvictErr(w, http.StatusNotFound, errors.New("unknown endpoint_id "+req.EndpointID), nil)
		return
	}
	res := evict.Run(eps, pressure.Snapshot(eps), req.EndpointID, eraseFn)
	log.Printf("slot-manager: evict cleared %d slot(s) on %d endpoint(s); unreachable=%v errors=%v",
		res.Cleared, res.Endpoints, res.Unreachable, res.Errors)
	if res.Endpoints == 0 {
		msg := "no reachable llama endpoint to evict"
		if len(res.Unreachable) > 0 {
			msg += " (unreachable: " + strings.Join(res.Unreachable, ", ") + ")"
		}
		writeEvictErr(w, http.StatusServiceUnavailable, errors.New(msg), &res)
		return
	}
	if res.Cleared == 0 {
		msg := "evict failed: no slots erased"
		if len(res.Errors) > 0 {
			msg += " (" + strings.Join(res.Errors, "; ") + ")"
		}
		writeEvictErr(w, http.StatusBadGateway, errors.New(msg), &res)
		return
	}
	_ = json.NewEncoder(w).Encode(map[string]any{
		"ok": len(res.Unreachable) == 0 && len(res.Errors) == 0,
		"cleared": res.Cleared, "endpoints": res.Endpoints,
		"skipped": res.Skipped, "unreachable": res.Unreachable, "errors": res.Errors,
	})
}

func hasEndpoint(eps []pressure.Endpoint, id string) bool {
	for _, ep := range eps {
		if ep.EndpointID == id {
			return true
		}
	}
	return false
}

func writeEvictErr(w http.ResponseWriter, code int, err error, res *evict.Result) {
	w.WriteHeader(code)
	body := map[string]any{"ok": false, "error": err.Error()}
	if res != nil {
		if len(res.Errors) > 0 {
			body["errors"] = res.Errors
		}
		if len(res.Unreachable) > 0 {
			body["unreachable"] = res.Unreachable
		}
		if len(res.Skipped) > 0 {
			body["skipped"] = res.Skipped
		}
		body["cleared"] = res.Cleared
		body["endpoints"] = res.Endpoints
	}
	_ = json.NewEncoder(w).Encode(body)
}
