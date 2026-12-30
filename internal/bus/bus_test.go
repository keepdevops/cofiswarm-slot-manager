package bus

import (
	"encoding/json"
	"testing"

	"github.com/keepdevops/cofiswarm-slot-manager/internal/pressure"
)

func fakeDeps(evicted *int) Deps {
	eps := []pressure.Endpoint{
		{EndpointID: "e1", Engine: "llama", Host: "h1", Port: 8086},
		{EndpointID: "e2", Engine: "llama", Host: "h2", Port: 8087},
	}
	usage := 0.9
	return Deps{
		Endpoints: func() []pressure.Endpoint { return eps },
		Snapshot: func([]pressure.Endpoint) []pressure.Entry {
			return []pressure.Entry{
				{EndpointID: "e1", Port: 8086, OK: true, SlotsTotal: 4, Usage: &usage},
				{EndpointID: "e2", Port: 8087, OK: true, SlotsTotal: 2, Usage: &usage},
			}
		},
		Evict: func(host string, port, slots int) int { *evicted += slots; return slots },
	}
}

func TestPressureMapsReadings(t *testing.T) {
	out, err := Routes(fakeDeps(new(int)))[SubjPressure](nil)
	if err != nil {
		t.Fatal(err)
	}
	r := out.(pressureReply)
	if !r.OK || len(r.Readings) != 2 || r.Readings[0].Host != "h1" || r.Readings[0].Slots != 4 {
		t.Fatalf("got %+v", r)
	}
	if r.Readings[0].Usage == nil || *r.Readings[0].Usage != 0.9 || !r.Readings[0].OK {
		t.Fatalf("usage not mapped: %+v", r.Readings[0])
	}
}

func TestPressureUnreachableIsNotSilentZero(t *testing.T) {
	eps := []pressure.Endpoint{{EndpointID: "down", Engine: "llama", Host: "h", Port: 9}}
	d := Deps{
		Endpoints: func() []pressure.Endpoint { return eps },
		Snapshot: func([]pressure.Endpoint) []pressure.Entry {
			return []pressure.Entry{{
				EndpointID: "down", Port: 9, OK: false, Error: "unreachable: /props and /slots failed",
			}}
		},
		Evict: func(string, int, int) int { return 0 },
	}
	out, err := Routes(d)[SubjPressure](nil)
	if err != nil {
		t.Fatal(err)
	}
	r := out.(pressureReply)
	if r.OK || r.Error == "" || len(r.Readings) != 1 {
		t.Fatalf("want ok=false with error, got %+v", r)
	}
	rd := r.Readings[0]
	if rd.OK || rd.Usage != nil || rd.Error == "" {
		t.Fatalf("per-server must not silently zero usage: %+v", rd)
	}
}

func TestEvictAllEndpoints(t *testing.T) {
	evicted := 0
	out, _ := Routes(fakeDeps(&evicted))[SubjEvict]([]byte(`{}`))
	r := out.(evictReply)
	if !r.OK || r.Endpoints != 2 || r.Cleared != 6 { // 4 + 2 slots
		t.Fatalf("got %+v", r)
	}
}

func TestEvictSingleEndpoint(t *testing.T) {
	evicted := 0
	out, _ := Routes(fakeDeps(&evicted))[SubjEvict]([]byte(`{"endpoint_id":"e2"}`))
	r := out.(evictReply)
	if !r.OK || r.Endpoints != 1 || r.Cleared != 2 {
		t.Fatalf("got %+v", r)
	}
}

func TestEvictUnknownEndpoint(t *testing.T) {
	out, err := Routes(fakeDeps(new(int)))[SubjEvict]([]byte(`{"endpoint_id":"nope"}`))
	if err != nil {
		t.Fatal(err)
	}
	r := out.(evictReply)
	if r.OK || r.Error == "" || r.Cleared != 0 {
		t.Fatalf("unknown endpoint_id must be ok=false with error: %+v", r)
	}
}

func TestEvictReplyFieldNames(t *testing.T) {
	out, _ := Routes(fakeDeps(new(int)))[SubjEvict]([]byte(`{}`))
	b, _ := json.Marshal(out)
	var m map[string]any
	_ = json.Unmarshal(b, &m)
	for _, k := range []string{"schema_version", "ok", "cleared", "endpoints"} {
		if _, ok := m[k]; !ok {
			t.Fatalf("missing %q in %s", k, b)
		}
	}
}
