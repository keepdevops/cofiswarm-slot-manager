package kvclient

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestEvaluateReturnsDecision(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/evaluate" || r.Method != http.MethodPost {
			t.Fatalf("unexpected %s %s", r.Method, r.URL.Path)
		}
		var body map[string]any
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Fatal(err)
		}
		if body["kv_pressure"] != 0.8 {
			t.Fatalf("kv_pressure = %v", body["kv_pressure"])
		}
		_ = json.NewEncoder(w).Encode(Decision{
			AutoClear: true, ProactiveEvict: false, Reason: "high",
		})
	}))
	defer ts.Close()

	d, ok := Evaluate(ts.URL, 0.8)
	if !ok || !d.AutoClear || d.ProactiveEvict || d.Reason != "high" {
		t.Fatalf("got %+v ok=%v", d, ok)
	}
}

func TestEvaluateTransportErrorIsNotOK(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	url := ts.URL
	ts.Close()
	if _, ok := Evaluate(url, 0.5); ok {
		t.Fatal("want ok=false on transport error")
	}
}

func TestEvaluateNon2xxIsNotOK(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusBadGateway)
	}))
	defer ts.Close()
	if _, ok := Evaluate(ts.URL, 0.5); ok {
		t.Fatal("want ok=false on non-2xx")
	}
}

func TestEvaluateBadJSONIsNotOK(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`not-json`))
	}))
	defer ts.Close()
	if _, ok := Evaluate(ts.URL, 0.5); ok {
		t.Fatal("want ok=false on bad JSON")
	}
}
