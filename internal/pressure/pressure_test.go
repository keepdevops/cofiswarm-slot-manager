package pressure

import (
	"net"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
)

func TestSnapshotComputesLlamaUsage(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/props":
			_, _ = w.Write([]byte(`{"total_slots":2,"n_ctx":1000}`))
		case "/slots":
			_, _ = w.Write([]byte(`[{"id":0,"n":500},{"id":1,"n":0}]`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer ts.Close()
	host, portStr, _ := net.SplitHostPort(strings.TrimPrefix(ts.URL, "http://"))
	port, _ := strconv.Atoi(portStr)

	got := Snapshot([]Endpoint{{EndpointID: "t", Engine: "llama", Host: host, Port: port}})
	if len(got) != 1 {
		t.Fatalf("entries = %d", len(got))
	}
	e := got[0]
	if !e.OK || e.SlotsTotal != 2 || e.SlotsBusy != 1 {
		t.Fatalf("entry = %+v", e)
	}
	if e.Usage == nil || *e.Usage < 0.24 || *e.Usage > 0.26 { // 500 / (1000*2)
		t.Fatalf("usage = %v, want ~0.25", e.Usage)
	}
}

func hostPort(t *testing.T, url string) (string, int) {
	t.Helper()
	host, portStr, err := net.SplitHostPort(strings.TrimPrefix(url, "http://"))
	if err != nil {
		t.Fatal(err)
	}
	port, _ := strconv.Atoi(portStr)
	return host, port
}

func TestSnapshotMLXUpIsZeroPressure(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/models" {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		_, _ = w.Write([]byte(`{"data":[]}`))
	}))
	defer ts.Close()
	host, port := hostPort(t, ts.URL)
	got := Snapshot([]Endpoint{{EndpointID: "m", Engine: "mlx", Host: host, Port: port}})
	if len(got) != 1 || !got[0].OK || got[0].Usage == nil || *got[0].Usage != 0 || got[0].Error != "" {
		t.Fatalf("reachable mlx entry = %+v", got)
	}
}

func TestSnapshotMLXHealthOnlyIsNotOK(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/health" { // answers /health but not the OpenAI route
			w.WriteHeader(http.StatusNotFound)
			return
		}
		_, _ = w.Write([]byte(`{"status":"ok"}`))
	}))
	defer ts.Close()
	host, port := hostPort(t, ts.URL)
	if got := Snapshot([]Endpoint{{Engine: "mlx", Host: host, Port: port}}); got[0].OK {
		t.Fatalf("the rule is GET /v1/models; /health alone must not count: %+v", got[0])
	}
}

func TestSnapshotMLXDownIsNotOK(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	host, port := hostPort(t, ts.URL)
	ts.Close() // nothing listening on that port any more
	got := Snapshot([]Endpoint{{EndpointID: "m", Engine: "mlx", Host: host, Port: port}})
	if len(got) != 1 || got[0].OK || got[0].Usage != nil || got[0].Error == "" {
		t.Fatalf("down mlx must not report ok (the old hardcode did): %+v", got)
	}
}

func TestSnapshotLlamaCacheTokensWithoutN(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/props":
			_, _ = w.Write([]byte(`{"total_slots":2,"n_ctx":1000}`))
		case "/slots":
			// Newer llama.cpp: no `n`; use cache_tokens + is_processing.
			_, _ = w.Write([]byte(`[
				{"id":0,"is_processing":true,"cache_tokens":500},
				{"id":1,"is_processing":false,"cache_tokens":0}
			]`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer ts.Close()
	host, port := hostPort(t, ts.URL)
	got := Snapshot([]Endpoint{{EndpointID: "t", Engine: "llama", Host: host, Port: port}})
	e := got[0]
	if !e.OK || e.SlotsBusy != 1 || e.Usage == nil || *e.Usage < 0.24 || *e.Usage > 0.26 {
		t.Fatalf("cache_tokens entry = %+v usage=%v", e, e.Usage)
	}
}

func TestSnapshotLlamaNPastWithoutN(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/props":
			_, _ = w.Write([]byte(`{"total_slots":1,"default_generation_settings":{"n_ctx":2000}}`))
		case "/slots":
			_, _ = w.Write([]byte(`[{"id":0,"is_processing":true,"n_past":400}]`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer ts.Close()
	host, port := hostPort(t, ts.URL)
	got := Snapshot([]Endpoint{{Engine: "llama", Host: host, Port: port}})
	e := got[0]
	if !e.OK || e.Usage == nil || *e.Usage < 0.19 || *e.Usage > 0.21 { // 400/2000
		t.Fatalf("n_past entry = %+v usage=%v", e, e.Usage)
	}
}

func TestSnapshotLlamaNextTokenNDecoded(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/props":
			_, _ = w.Write([]byte(`{"total_slots":1,"n_ctx":1000}`))
		case "/slots":
			// No cache_tokens / n_past / n — accumulate next_token[].n_decoded while processing.
			_, _ = w.Write([]byte(`[{
				"id":0,
				"is_processing":true,
				"next_token":[{"n_decoded":150},{"n_decoded":50}]
			}]`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer ts.Close()
	host, port := hostPort(t, ts.URL)
	got := Snapshot([]Endpoint{{Engine: "llama", Host: host, Port: port}})
	e := got[0]
	if !e.OK || e.SlotsBusy != 1 || e.Usage == nil || *e.Usage < 0.19 || *e.Usage > 0.21 { // 200/1000
		t.Fatalf("next_token entry = %+v usage=%v", e, e.Usage)
	}
	if e.KVUsed == nil || *e.KVUsed != 200 {
		t.Fatalf("kv_used = %v, want 200", e.KVUsed)
	}
}

func TestSnapshotLlamaUnreachableSetsError(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	host, port := hostPort(t, ts.URL)
	ts.Close()
	got := Snapshot([]Endpoint{{EndpointID: "down", Engine: "llama", Host: host, Port: port}})
	if got[0].OK || got[0].Usage != nil || got[0].Error == "" {
		t.Fatalf("unreachable llama must set error, not silent zero: %+v", got[0])
	}
}

func TestSlotUsagePrefersCacheTokensOverN(t *testing.T) {
	used, busy, seen := slotUsage(map[string]any{
		"n":             float64(999),
		"cache_tokens":  float64(10),
		"is_processing": true,
	})
	if !seen || used != 10 || !busy {
		t.Fatalf("used=%d busy=%v seen=%v", used, busy, seen)
	}
}
