package main

import (
	"context"
	"flag"
	"log"
	"net/http"
	"os"
	"os/signal"
	"strconv"
	"syscall"
	"time"

	"github.com/keepdevops/cofiswarm-observer-sdk/pkg/buspresence"
	"github.com/keepdevops/cofiswarm-observer-sdk/pkg/servicecomponent"
	"github.com/keepdevops/cofiswarm-slot-manager/internal/bus"
	"github.com/keepdevops/cofiswarm-slot-manager/internal/control"
	"github.com/keepdevops/cofiswarm-slot-manager/internal/evict"
	"github.com/keepdevops/cofiswarm-slot-manager/internal/httpapi"
	"github.com/keepdevops/cofiswarm-slot-manager/internal/kvclient"
	"github.com/keepdevops/cofiswarm-slot-manager/internal/pressure"
)

func main() {
	addr := flag.String("listen", defaultListen(), "listen address (HTTP mode; default 127.0.0.1:8013)")
	cfg := flag.String("config", "", "endpoints json path")
	busMode := flag.Bool("bus", false, "serve .slots.* on the NATS observer bus instead of HTTP")
	natsURL := flag.String("nats", "nats://127.0.0.1:4222", "NATS URL (bus mode)")
	flag.Parse()
	// Standalone config resolution — no FHS coupling. Order: -config flag, then
	// COFISWARM_SLOT_MANAGER_CONFIG. There is no bundled roster: the deployment renders the
	// endpoints of the model servers it actually runs (configs/endpoints.example.json shows the shape).
	if *cfg == "" {
		*cfg = os.Getenv("COFISWARM_SLOT_MANAGER_CONFIG")
	}
	if *cfg == "" {
		log.Fatal("slot-manager: no endpoints config — pass -config or set COFISWARM_SLOT_MANAGER_CONFIG")
	}
	srv, err := httpapi.New(*cfg)
	if err != nil {
		// Serving empty pressure would read as "no load" — fail instead.
		log.Fatalf("slot-manager: endpoints config %s: %v", *cfg, err)
	}

	if *busMode {
		serveBus(*natsURL, srv)
		return
	}

	// Pressure-driven auto-clear loop (default-off). When COFISWARM_KVPOOL_URL is set, the
	// slot-manager snapshots pressure, asks kvpool what to do, and evicts when it fires.
	if kvURL := os.Getenv("COFISWARM_KVPOOL_URL"); kvURL != "" {
		go runControl(srv, kvURL)
		log.Printf("slot-manager control loop on (kvpool=%s)", kvURL)
	}

	// Carrier presence (broker-free, default-off via COFISWARM_BRIDGE_URL): appear in the
	// observer live roster over the zmq-bridge without needing a NATS broker.
	// When COFISWARM_ZMQ_PUBLISH_ADDR is set, the observer SDK publishes presence over native
	// ZMQ PUB instead of the HTTP bridge URL.
	stopPresence := buspresence.StartPresence(os.Getenv("COFISWARM_BRIDGE_URL"), "slot-manager", map[string]any{"name": "slot-manager"})

	httpSrv := &http.Server{Addr: *addr, Handler: srv.Handler()}
	go func() {
		log.Printf("slot-manager listening on %s", *addr)
		if err := httpSrv.ListenAndServe(); err != nil && err != http.ErrServerClosed {
			log.Fatalf("slot-manager: server error: %v", err)
		}
	}()

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	<-ctx.Done()
	log.Printf("slot-manager: shutting down")
	stopPresence() // carrier goodbye -> offline
	shutCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := httpSrv.Shutdown(shutCtx); err != nil {
		log.Printf("slot-manager: graceful shutdown: %v", err)
	}
}

// defaultListen binds loopback by default. Override with -listen, SLOT_MANAGER_LISTEN, or
// COFISWARM_SLOT_MANAGER_LISTEN (e.g. 0.0.0.0:8013 for container publish).
func defaultListen() string {
	for _, k := range []string{"SLOT_MANAGER_LISTEN", "COFISWARM_SLOT_MANAGER_LISTEN"} {
		if v := os.Getenv(k); v != "" {
			return v
		}
	}
	return "127.0.0.1:8013"
}

func serveBus(url string, srv *httpapi.Server) {
	nc, err := servicecomponent.Connect(url, "cofiswarm-slot-manager")
	if err != nil {
		log.Fatalf("bus connect %s: %v", url, err)
	}
	defer nc.Close()
	deps := bus.Deps{
		Endpoints: srv.Endpoints,
		Snapshot:  pressure.Snapshot,
		Evict:     evict.EndpointKV,
	}
	comp := servicecomponent.New(nc, "slot-manager", "slot-manager", bus.Routes(deps))
	if err := comp.Start(); err != nil {
		log.Fatalf("bus start: %v", err)
	}
	defer comp.Shutdown()
	log.Printf("slot-manager on bus %s (.slots.pressure/.slots.evict)", url)

	sig := make(chan os.Signal, 1)
	signal.Notify(sig, syscall.SIGINT, syscall.SIGTERM)
	<-sig
	log.Print("slot-manager bus stopping")
}

func runControl(srv *httpapi.Server, kvURL string) {
	interval := 10 * time.Second
	if v := os.Getenv("COFISWARM_CONTROL_INTERVAL_SECS"); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n > 0 {
			interval = time.Duration(n) * time.Second
		}
	}
	deps := control.Deps{
		Snapshot: func() []control.Reading {
			eps := srv.Endpoints()
			return control.ReadingsFrom(pressure.Snapshot(eps), eps)
		},
		Evaluate: func(usage float64) (bool, bool) {
			d, ok := kvclient.Evaluate(kvURL, usage)
			if !ok {
				return false, false
			}
			return d.AutoClear, d.ProactiveEvict
		},
		Evict: func(r control.Reading) int {
			return evict.EndpointKV(r.Host, r.Port, r.Slots)
		},
	}
	control.Run(context.Background(), deps, interval)
}
