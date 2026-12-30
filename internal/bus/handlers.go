package bus

import (
	"encoding/json"

	"github.com/keepdevops/cofiswarm-observer-sdk/pkg/servicecomponent"
	"github.com/keepdevops/cofiswarm-slot-manager/internal/evict"
	"github.com/keepdevops/cofiswarm-slot-manager/internal/pressure"
)

// Capability subjects (must match observer's bus/subjects.py).
const (
	SubjPressure = servicecomponent.Prefix + ".slots.pressure"
	SubjEvict    = servicecomponent.Prefix + ".slots.evict"
)

// Deps inject the slot-manager's logic so the routes are testable without live servers
// (mirrors internal/control.Deps).
type Deps struct {
	Endpoints func() []pressure.Endpoint
	Snapshot  func([]pressure.Endpoint) []pressure.Entry
	Evict     func(host string, port, slots int) int
}

// Routes wires the slot-manager to the .slots.* subjects. Reply field names mirror observer's
// bus/contracts/resource.py (PressureReply / EvictReply).
func Routes(d Deps) map[string]servicecomponent.Handler {
	return map[string]servicecomponent.Handler{
		SubjPressure: pressureHandler(d),
		SubjEvict:    evictHandler(d),
	}
}

func pressureHandler(d Deps) servicecomponent.Handler {
	return func([]byte) (any, error) {
		eps := d.Endpoints()
		hostByPort := make(map[int]string, len(eps))
		for _, ep := range eps {
			hostByPort[ep.Port] = ep.Host
		}
		entries := d.Snapshot(eps)
		out := make([]reading, 0, len(entries))
		allOK := true
		var firstErr string
		for _, e := range entries {
			rd := reading{
				EndpointID: e.EndpointID, Host: hostByPort[e.Port],
				Port: e.Port, Slots: e.SlotsTotal, OK: e.OK,
			}
			if e.OK {
				if e.Usage != nil {
					rd.Usage = e.Usage
				}
			} else {
				allOK = false
				rd.Error = e.Error
				if rd.Error == "" {
					rd.Error = "unreachable"
				}
				if firstErr == "" {
					firstErr = rd.Error
				}
			}
			out = append(out, rd)
		}
		return pressureReply{
			SchemaVersion: servicecomponent.SchemaVersion,
			OK:            allOK,
			Error:         firstErr,
			Readings:      out,
		}, nil
	}
}

func evictHandler(d Deps) servicecomponent.Handler {
	return func(data []byte) (any, error) {
		var req struct {
			EndpointID string `json:"endpoint_id"`
		}
		if len(data) > 0 {
			if err := json.Unmarshal(data, &req); err != nil {
				return nil, err
			}
		}
		eps := d.Endpoints()
		if req.EndpointID != "" && !hasEndpoint(eps, req.EndpointID) {
			return evictReply{
				SchemaVersion: servicecomponent.SchemaVersion,
				OK:            false,
				Error:         "unknown endpoint_id " + req.EndpointID,
			}, nil
		}
		res := evict.Run(eps, d.Snapshot(eps), req.EndpointID, d.Evict)
		ok := res.Cleared > 0 && len(res.Unreachable) == 0 && len(res.Errors) == 0
		reply := evictReply{
			SchemaVersion: servicecomponent.SchemaVersion,
			OK:            ok,
			Cleared:       res.Cleared,
			Endpoints:     res.Endpoints,
			Skipped:       res.Skipped,
			Unreachable:   res.Unreachable,
			Errors:        res.Errors,
		}
		if !ok {
			switch {
			case req.EndpointID != "" && res.Endpoints == 0 && len(res.Unreachable) == 0 && len(res.Skipped) > 0:
				reply.Error = "no reachable llama endpoint to evict"
			case res.Cleared == 0 && len(res.Errors) > 0:
				reply.Error = "evict failed: no slots erased"
			case res.Endpoints == 0:
				reply.Error = "no reachable llama endpoint to evict"
			case len(res.Unreachable) > 0:
				reply.Error = "one or more endpoints unreachable"
			}
		}
		return reply, nil
	}
}

func hasEndpoint(eps []pressure.Endpoint, id string) bool {
	for _, ep := range eps {
		if ep.EndpointID == id {
			return true
		}
	}
	return false
}

type reading struct {
	EndpointID string   `json:"endpoint_id"`
	Host       string   `json:"host"`
	Port       int      `json:"port"`
	Slots      int      `json:"slots"`
	Usage      *float64 `json:"usage"` // nil when the server was unreachable (not silent zero)
	OK         bool     `json:"ok"`
	Error      string   `json:"error,omitempty"`
}

type pressureReply struct {
	SchemaVersion string    `json:"schema_version"`
	OK            bool      `json:"ok"`
	Error         string    `json:"error,omitempty"`
	Readings      []reading `json:"readings"`
}

type evictReply struct {
	SchemaVersion string   `json:"schema_version"`
	OK            bool     `json:"ok"`
	Error         string   `json:"error,omitempty"`
	Cleared       int      `json:"cleared"`
	Endpoints     int      `json:"endpoints"`
	Skipped       []string `json:"skipped,omitempty"`
	Unreachable   []string `json:"unreachable,omitempty"`
	Errors        []string `json:"errors,omitempty"`
}
