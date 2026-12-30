package evict

import (
	"testing"

	"github.com/keepdevops/cofiswarm-slot-manager/internal/pressure"
)

func TestRunSkipsMLXAndUnreachable(t *testing.T) {
	eps := []pressure.Endpoint{
		{EndpointID: "up", Engine: "llama", Host: "h", Port: 1},
		{EndpointID: "down", Engine: "llama", Host: "h", Port: 2},
		{EndpointID: "m", Engine: "mlx", Host: "h", Port: 3},
	}
	entries := []pressure.Entry{
		{EndpointID: "up", OK: true, SlotsTotal: 3},
		{EndpointID: "down", OK: false},
		{EndpointID: "m", OK: true},
	}
	var called []int
	r := Run(eps, entries, "", func(_ string, port, slots int) int {
		called = append(called, port)
		return slots
	})
	if r.Cleared != 3 || r.Endpoints != 1 || len(called) != 1 || called[0] != 1 {
		t.Fatalf("want only the reachable llama endpoint erased (3 slots), got %+v calls=%v", r, called)
	}
	if len(r.Unreachable) != 1 || r.Unreachable[0] != "down" || len(r.Skipped) != 1 {
		t.Fatalf("unreachable/skipped not reported: %+v", r)
	}
}

func TestRunOnlyOneEndpoint(t *testing.T) {
	eps := []pressure.Endpoint{{EndpointID: "a", Port: 1}, {EndpointID: "b", Port: 2}}
	r := Run(eps, nil, "b", func(_ string, port, slots int) int { return slots })
	if r.Endpoints != 1 || r.Cleared != 1 {
		t.Fatalf("got %+v", r)
	}
}

func TestRunEraseFailureReportsErrors(t *testing.T) {
	eps := []pressure.Endpoint{{EndpointID: "up", Engine: "llama", Host: "h", Port: 1}}
	entries := []pressure.Entry{{EndpointID: "up", OK: true, SlotsTotal: 2}}
	r := Run(eps, entries, "", func(string, int, int) int { return 0 })
	if r.Cleared != 0 || r.Endpoints != 1 || len(r.Errors) != 1 {
		t.Fatalf("want erase failure recorded, got %+v", r)
	}
}
