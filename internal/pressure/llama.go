package pressure

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"time"
)

type Endpoint struct {
	EndpointID string   `json:"endpoint_id"`
	Engine     string   `json:"engine"`
	Host       string   `json:"host"`
	Port       int      `json:"port"`
	Names      []string `json:"names"`
	DraftMax   int      `json:"draft_max"`
}

type Entry struct {
	Port       int      `json:"port"`
	Names      []string `json:"names"`
	Backend    string   `json:"backend"`
	OK         bool     `json:"ok"`
	Usage      *float64 `json:"usage"`
	KVUsed     *int64   `json:"kv_used"`
	KVTotal    *int64   `json:"kv_total"`
	SlotsBusy  int      `json:"slots_busy"`
	SlotsTotal int      `json:"slots_total"`
	EndpointID string   `json:"endpoint_id,omitempty"`
	Error      string   `json:"error,omitempty"` // why ok is false, when known
}

func Snapshot(endpoints []Endpoint) []Entry {
	out := make([]Entry, 0, len(endpoints))
	for _, ep := range endpoints {
		if ep.Engine == "mlx" {
			out = append(out, queryMLX(ep))
			continue
		}
		out = append(out, queryLlama(ep))
	}
	return out
}

func queryLlama(ep Endpoint) Entry {
	e := Entry{
		Port: ep.Port, Names: ep.Names, Backend: "llama",
		EndpointID: ep.EndpointID,
	}
	client := &http.Client{Timeout: 3 * time.Second}
	base := fmt.Sprintf("http://%s:%d", ep.Host, ep.Port)

	var nCtx int64
	var totalSlots int
	propsOK := false
	if body, ok := get(client, base+"/props"); ok {
		propsOK = true
		var j map[string]any
		if json.Unmarshal(body, &j) == nil {
			if v, ok := j["total_slots"].(float64); ok {
				totalSlots = int(v)
			}
			if gs, ok := j["default_generation_settings"].(map[string]any); ok {
				if v, ok := gs["n_ctx"].(float64); ok {
					nCtx = int64(v)
				}
			}
			if nCtx == 0 {
				if v, ok := j["n_ctx"].(float64); ok {
					nCtx = int64(v)
				}
			}
		}
	}

	var kvUsed int64
	var busy int
	slotsOK := false
	kvFieldSeen := false
	if body, ok := get(client, base+"/slots"); ok {
		var slots []map[string]any
		if json.Unmarshal(body, &slots) == nil {
			slotsOK = true
			totalSlots = len(slots)
			for _, s := range slots {
				used, isBusy, seen := slotUsage(s)
				if seen {
					kvFieldSeen = true
				}
				if used > 0 {
					kvUsed += used
				}
				if isBusy {
					busy++
				}
			}
		}
	}

	if !slotsOK && !propsOK {
		e.Error = "unreachable: /props and /slots failed"
		return e
	}
	if !slotsOK {
		e.Error = "no /slots available; restart llama-server with --slots"
		return e
	}

	if totalSlots < 1 {
		totalSlots = 1
	}
	kvTotal := nCtx * int64(totalSlots)
	e.SlotsBusy = busy
	e.SlotsTotal = totalSlots

	if kvTotal > 0 && kvFieldSeen {
		u := float64(kvUsed) / float64(kvTotal)
		if u < 0 {
			u = 0
		}
		if u > 1 {
			u = 1
		}
		e.Usage = &u
		e.KVUsed = &kvUsed
		e.KVTotal = &kvTotal
		e.OK = true
		return e
	}
	if totalSlots > 0 && !kvFieldSeen {
		// No KV token fields on slots — fall back to busy/total (legacy `n` path also sets busy).
		u := float64(busy) / float64(totalSlots)
		e.Usage = &u
		e.KVUsed = &kvUsed
		if kvTotal > 0 {
			e.KVTotal = &kvTotal
		}
		e.OK = true
		return e
	}
	if kvTotal > 0 {
		u := float64(kvUsed) / float64(kvTotal)
		if u < 0 {
			u = 0
		}
		if u > 1 {
			u = 1
		}
		e.Usage = &u
		e.KVUsed = &kvUsed
		e.KVTotal = &kvTotal
		e.OK = true
		return e
	}
	e.Error = "could not derive KV usage from /slots"
	return e
}

// slotUsage ports legacy/cpp/pressure_snapshot_llama_parse.h: prefer cache_tokens, then
// n_past, then next_token[].n_decoded while is_processing; fall back to the older `n` field
// so pre-field-rename llama.cpp servers still work.
func slotUsage(s map[string]any) (used int64, busy bool, kvFieldSeen bool) {
	processing, _ := s["is_processing"].(bool)
	busy = processing

	c, ok := jsonInt64(s, "cache_tokens")
	if !ok {
		c, ok = jsonInt64(s, "n_past")
	}
	if ok {
		kvFieldSeen = true
	}
	if !ok && processing {
		if nt, isArr := s["next_token"].([]any); isArr {
			kvFieldSeen = true
			var acc int64
			for _, item := range nt {
				m, isObj := item.(map[string]any)
				if !isObj {
					continue
				}
				if v, vok := jsonInt64(m, "n_decoded"); vok {
					acc += v
				}
			}
			c, ok = acc, true
		}
	}
	if !ok {
		// Older llama.cpp exposed tokens-in-slot as `n`.
		if v, vok := jsonInt64(s, "n"); vok {
			kvFieldSeen = true
			c = v
			if v > 0 {
				busy = true
			}
			ok = true
		}
	}
	if ok && c > 0 {
		used = c
	}
	return used, busy, kvFieldSeen
}

func jsonInt64(m map[string]any, key string) (int64, bool) {
	v, ok := m[key]
	if !ok || v == nil {
		return 0, false
	}
	switch n := v.(type) {
	case float64:
		return int64(n), true
	case json.Number:
		i, err := n.Int64()
		return i, err == nil
	case int:
		return int64(n), true
	case int64:
		return n, true
	default:
		return 0, false
	}
}

func get(client *http.Client, url string) ([]byte, bool) {
	resp, err := client.Get(url)
	if err != nil {
		return nil, false
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, false
	}
	b, err := io.ReadAll(resp.Body)
	return b, err == nil
}
