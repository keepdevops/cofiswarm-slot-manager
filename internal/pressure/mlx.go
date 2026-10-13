package pressure

import (
	"fmt"
	"io"
	"net/http"
	"time"
)

// mlxProbePaths are tried in order; mlx_lm.server serves both (/health since 0.2x).
var mlxProbePaths = []string{"/health", "/v1/models"}

// checkMLX reports whether the mlx_lm server at base answers a health route with a 2xx.
// It returns the last failure when none does.
func checkMLX(client *http.Client, base string) error {
	var last error
	for _, p := range mlxProbePaths {
		resp, err := client.Get(base + p)
		if err != nil {
			last = err
			continue
		}
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 1<<16))
		resp.Body.Close()
		if resp.StatusCode >= 200 && resp.StatusCode <= 299 {
			return nil
		}
		last = fmt.Errorf("GET %s%s: %s", base, p, resp.Status)
	}
	return last
}

// queryMLX probes an MLX endpoint instead of assuming it is up. mlx_lm.server exposes no KV
// slot data, so a reachable server reports zero pressure; an unreachable one reports
// ok=false with no usage (as a down llama endpoint does) and the reason in Error.
func queryMLX(ep Endpoint) Entry {
	e := Entry{Port: ep.Port, Names: ep.Names, Backend: "mlx", EndpointID: ep.EndpointID}
	client := &http.Client{Timeout: 3 * time.Second}
	if err := checkMLX(client, fmt.Sprintf("http://%s:%d", ep.Host, ep.Port)); err != nil {
		e.Error = err.Error()
		return e
	}
	zero := 0.0
	e.OK, e.Usage = true, &zero
	return e
}
