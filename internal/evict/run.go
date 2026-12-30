package evict

import (
	"fmt"

	"github.com/keepdevops/cofiswarm-slot-manager/internal/pressure"
)

// Result reports one eviction pass.
type Result struct {
	Cleared     int      `json:"cleared"`               // slots erased
	Endpoints   int      `json:"endpoints"`             // llama endpoints attempted
	Skipped     []string `json:"skipped,omitempty"`     // expected skips, e.g. MLX has no KV slots
	Unreachable []string `json:"unreachable,omitempty"` // llama endpoints that could not be reached
	Errors      []string `json:"errors,omitempty"`      // per-endpoint erase failures
}

// Run erases KV slots on every llama endpoint in eps (or only the one whose EndpointID is
// only, when set). entries is a pressure snapshot of eps: it supplies each endpoint's slot
// count, and an endpoint it reports as not ok is listed as unreachable rather than probed
// again. MLX endpoints expose no KV slots and are skipped. erase is EndpointKV in
// production; the shared loop serves both the HTTP route and the bus handler.
func Run(eps []pressure.Endpoint, entries []pressure.Entry, only string,
	erase func(host string, port, slots int) int) Result {
	byID := make(map[string]pressure.Entry, len(entries))
	for _, e := range entries {
		if e.EndpointID != "" {
			byID[e.EndpointID] = e
		}
	}
	var r Result
	for _, ep := range eps {
		if only != "" && ep.EndpointID != only {
			continue
		}
		label := ep.EndpointID
		if label == "" {
			label = ep.Host
		}
		if ep.Engine == "mlx" {
			r.Skipped = append(r.Skipped, label+": mlx has no KV slots")
			continue
		}
		slots := 1
		if e, ok := byID[ep.EndpointID]; ok {
			if !e.OK {
				r.Unreachable = append(r.Unreachable, label)
				continue
			}
			if e.SlotsTotal > slots {
				slots = e.SlotsTotal
			}
		}
		n := erase(ep.Host, ep.Port, slots)
		r.Endpoints++
		if n == 0 {
			r.Errors = append(r.Errors, fmt.Sprintf("%s: no slots erased", label))
			continue
		}
		r.Cleared += n
	}
	return r
}
