package httpapi

import (
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
)

// fakeLlama serves the llama-server routes Snapshot and EndpointKV use; erases counts POSTs.
func fakeLlama(t *testing.T, erases *int32) (string, int) {
	t.Helper()
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/props":
			_, _ = w.Write([]byte(`{"total_slots":2,"n_ctx":1000}`))
		case r.URL.Path == "/slots" && r.Method == http.MethodGet:
			_, _ = w.Write([]byte(`[{"id":0,"n":10},{"id":1,"n":0}]`))
		case strings.HasPrefix(r.URL.Path, "/slots/") && r.URL.Query().Get("action") == "erase":
			atomic.AddInt32(erases, 1)
			_, _ = w.Write([]byte(`{}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	t.Cleanup(ts.Close)
	host, p, _ := net.SplitHostPort(strings.TrimPrefix(ts.URL, "http://"))
	port, _ := strconv.Atoi(p)
	return host, port
}

func serverWith(t *testing.T, endpoints string) http.Handler {
	t.Helper()
	path := filepath.Join(t.TempDir(), "endpoints.json")
	if err := os.WriteFile(path, []byte(endpoints), 0o644); err != nil {
		t.Fatal(err)
	}
	s, err := New(path)
	if err != nil {
		t.Fatal(err)
	}
	return s.Handler()
}

func post(h http.Handler, body string) *httptest.ResponseRecorder {
	rr := httptest.NewRecorder()
	h.ServeHTTP(rr, httptest.NewRequest(http.MethodPost, "/api/pressure/evict", strings.NewReader(body)))
	return rr
}

func TestEvictErasesReachableLlamaSlots(t *testing.T) {
	var erases int32
	host, port := fakeLlama(t, &erases)
	h := serverWith(t, fmt.Sprintf(`{"endpoints":[
		{"endpoint_id":"coder","engine":"llama","host":%q,"port":%d},
		{"endpoint_id":"scout","engine":"mlx","host":"127.0.0.1","port":1}]}`, host, port))
	rr := post(h, "")
	var got map[string]any
	_ = json.Unmarshal(rr.Body.Bytes(), &got)
	if rr.Code != http.StatusOK || got["cleared"] != float64(2) || got["ok"] != true {
		t.Fatalf("evict = %d %s", rr.Code, rr.Body)
	}
	if atomic.LoadInt32(&erases) != 2 {
		t.Fatalf("want 2 real erase requests, got %d", erases)
	}
	if skipped, _ := got["skipped"].([]any); len(skipped) != 1 {
		t.Fatalf("mlx endpoint should be reported as skipped: %v", got)
	}
}

func TestEvictNothingReachableIs503(t *testing.T) {
	h := serverWith(t, `{"endpoints":[{"endpoint_id":"coder","engine":"llama","host":"127.0.0.1","port":1}]}`)
	if rr := post(h, ""); rr.Code != http.StatusServiceUnavailable || !strings.Contains(rr.Body.String(), "coder") {
		t.Fatalf("want 503 naming the unreachable endpoint, got %d %s", rr.Code, rr.Body)
	}
}

func TestEvictRejectsUnknownEndpointAndGET(t *testing.T) {
	h := serverWith(t, `{"endpoints":[{"endpoint_id":"coder","engine":"llama","host":"127.0.0.1","port":1}]}`)
	if rr := post(h, `{"endpoint_id":"nope"}`); rr.Code != http.StatusNotFound {
		t.Fatalf("unknown endpoint_id = %d", rr.Code)
	}
	rr := httptest.NewRecorder()
	h.ServeHTTP(rr, httptest.NewRequest(http.MethodGet, "/api/pressure/evict", nil))
	if rr.Code != http.StatusMethodNotAllowed {
		t.Fatalf("GET = %d", rr.Code)
	}
}

func TestEvictAllEraseFailedIs502(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/props":
			_, _ = w.Write([]byte(`{"total_slots":2,"n_ctx":1000}`))
		case r.URL.Path == "/slots" && r.Method == http.MethodGet:
			_, _ = w.Write([]byte(`[{"id":0,"n":10},{"id":1,"n":0}]`))
		case strings.HasPrefix(r.URL.Path, "/slots/"):
			w.WriteHeader(http.StatusInternalServerError)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	t.Cleanup(ts.Close)
	host, p, _ := net.SplitHostPort(strings.TrimPrefix(ts.URL, "http://"))
	port, _ := strconv.Atoi(p)
	h := serverWith(t, fmt.Sprintf(
		`{"endpoints":[{"endpoint_id":"coder","engine":"llama","host":%q,"port":%d}]}`, host, port))
	rr := post(h, "")
	var got map[string]any
	_ = json.Unmarshal(rr.Body.Bytes(), &got)
	if rr.Code != http.StatusBadGateway || got["ok"] != false {
		t.Fatalf("want 502 ok=false when every erase fails, got %d %s", rr.Code, rr.Body)
	}
	errors, _ := got["errors"].([]any)
	if len(errors) == 0 {
		t.Fatalf("want per-endpoint errors, got %s", rr.Body)
	}
}

func TestEvictHasNoWildcardCORS(t *testing.T) {
	h := serverWith(t, `{"endpoints":[{"endpoint_id":"coder","engine":"llama","host":"127.0.0.1","port":1}]}`)
	rr := post(h, "")
	if rr.Header().Get("Access-Control-Allow-Origin") == "*" {
		t.Fatal("evict must not send wildcard CORS")
	}
}
