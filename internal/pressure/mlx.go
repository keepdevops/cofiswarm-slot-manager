package pressure

import (
	"fmt"
	"io"
	"net/http"
	"time"
)

// checkMLX applies the swarm's one reachability rule for OpenAI-compatible model servers:
// GET /v1/models answers 2xx within the client's timeout (3s).
func checkMLX(client *http.Client, base string) error {
	resp, err := client.Get(base + "/v1/models")
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 1<<16))
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		return fmt.Errorf("GET %s/v1/models: %s", base, resp.Status)
	}
	return nil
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
