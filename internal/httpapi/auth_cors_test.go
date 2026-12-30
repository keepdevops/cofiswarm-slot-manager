package httpapi

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestBearerAuthProtectsAPINotHealthz(t *testing.T) {
	t.Setenv("SLOT_MANAGER_TOKEN", "secret")
	t.Setenv("SLOT_MANAGER_CORS_ORIGIN", "")
	h := serverWith(t, `{"endpoints":[{"endpoint_id":"coder","engine":"llama","host":"127.0.0.1","port":1}]}`)

	rr := httptest.NewRecorder()
	h.ServeHTTP(rr, httptest.NewRequest(http.MethodGet, "/healthz", nil))
	if rr.Code != http.StatusOK {
		t.Fatalf("/healthz must stay open, got %d", rr.Code)
	}

	rr = httptest.NewRecorder()
	h.ServeHTTP(rr, httptest.NewRequest(http.MethodGet, "/api/pressure", nil))
	if rr.Code != http.StatusUnauthorized {
		t.Fatalf("/api/pressure without token = %d", rr.Code)
	}

	rr = httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/api/pressure", nil)
	req.Header.Set("Authorization", "Bearer secret")
	h.ServeHTTP(rr, req)
	if rr.Code != http.StatusOK {
		t.Fatalf("/api/pressure with token = %d %s", rr.Code, rr.Body)
	}
}

func TestConfigurableCORSOnPressure(t *testing.T) {
	t.Setenv("SLOT_MANAGER_TOKEN", "")
	t.Setenv("SLOT_MANAGER_CORS_ORIGIN", "https://observer.example")
	h := serverWith(t, `{"endpoints":[]}`)
	rr := httptest.NewRecorder()
	h.ServeHTTP(rr, httptest.NewRequest(http.MethodGet, "/api/pressure", nil))
	if got := rr.Header().Get("Access-Control-Allow-Origin"); got != "https://observer.example" {
		t.Fatalf("CORS = %q", got)
	}
}
