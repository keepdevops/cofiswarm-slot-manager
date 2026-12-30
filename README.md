# cofiswarm-slot-manager

HTTP (and optional NATS bus) sidecar that snapshots KV / slot pressure on configured llama.cpp and MLX inference endpoints and performs real KV slot eviction.

Part of [Cofiswarm](https://keepdevops.github.io/cofiswarm-desktop/). Author: Bret Kuhne, Coficube LLC.

## How it fits in Cofiswarm

Slot-manager sits beside the inference servers and the rest of the Go sidecars:

- **dispatch / modes / coordinator** send work to llama.cpp or MLX servers.
- **slot-manager** watches those servers’ KV / slot pressure and can erase llama.cpp slots when pressure is high.
- **kvpool** (optional) decides *when* to clear via `POST /v1/evaluate`; slot-manager’s control loop is the actuator.
- **observer** sees the process on the live roster when presence is enabled (`COFISWARM_BRIDGE_URL` and/or `COFISWARM_ZMQ_PUBLISH_ADDR`), and can call pressure/evict over NATS (`-bus`).

It does not spawn model servers or own the agent roster; deployments render `endpoints.json` for the servers they actually run.

## What it does

Given a JSON roster of inference endpoints (`endpoint_id`, `engine`, `host`, `port`, …), the process:

1. **Probes pressure**
   - `engine: "llama"` (default): `GET /props` and `GET /slots`. Usage is `kv_used / (n_ctx × slots)`.
     Slot token counts prefer newer llama.cpp fields when `n` is absent: `cache_tokens`, then `n_past`, then
     `next_token[].n_decoded` while `is_processing` is true (ported from `legacy/cpp/pressure_snapshot_llama_parse.h`).
     The older `n` field remains a fallback. Unreachable servers report `ok: false` with an `error` (not silent zero usage).
   - `engine: "mlx"`: reachability only via `GET /v1/models`. A reachable MLX server reports `ok: true` with **zero** usage (mlx_lm.server exposes no KV slot metrics).
2. **Evicts KV slots** on llama servers with `POST /slots/{id}?action=erase` (best-effort per slot). MLX endpoints are skipped (no KV slots). If every erase fails, HTTP returns **502** with `ok: false` and per-endpoint `errors` (not a false success).
3. Optionally runs a **control loop** when `COFISWARM_KVPOOL_URL` is set: periodically snapshots pressure, asks cofiswarm-kvpool `POST /v1/evaluate`, and evicts when the policy returns auto-clear or proactive-evict. **MLX endpoints are skipped** in this loop (same as manual eviction).
4. Optionally serves the same pressure/evict logic on the observer NATS bus (`-bus`) under `swarm.observer.slots.pressure` / `swarm.observer.slots.evict`. Pressure replies mark unreachable servers with `ok: false` / per-reading `error` (usage is null, not zero). Evict for an unknown `endpoint_id` returns `ok: false` with an error.

HTTP routes (default listen **`127.0.0.1:8013`** — loopback only; see breaking note below):

| Route | Method | Behavior |
|-------|--------|----------|
| `/healthz` | GET | Liveness (`ok`); no auth |
| `/api/pressure` | GET | JSON array of per-endpoint pressure entries |
| `/api/pressure/evict` | POST | Evict all llama endpoints, or one when body is `{"endpoint_id":"..."}` |
| `/v1/endpoints` | GET | Loaded roster |

When `SLOT_MANAGER_TOKEN` is set, `/api/pressure` and `/api/pressure/evict` require `Authorization: Bearer <token>`. `/healthz` stays open.

This repo is a self-supporting Go module of the larger Cofiswarm Go application (sidecar alongside dispatch, kvpool, modes, etc.). Deployment typically renders the endpoint roster for the model servers the host actually runs; `configs/endpoints.example.json` documents the shape. Legacy C++ coordinator pressure/evict sources remain under `legacy/cpp/` for reference.

## Requirements

- Go **1.25** (see `go.mod`)
- Network access to pull module deps (`github.com/keepdevops/cofiswarm-observer-sdk` and its transitive NATS/ZMQ clients)
- For useful pressure/evict: reachable llama.cpp servers that expose `/props`, `/slots`, and `/slots/{id}?action=erase`
- Optional: a running NATS broker for `-bus`; cofiswarm-kvpool for the control loop; cofiswarm-zmq-bridge / ZMQ publish addr for observer presence

## Install / build

```bash
make build
# → bin/cofiswarm-slot-manager
```

`make test` runs `go test ./...`, then rebuilds and checks the XDG-shaped standalone layout under `test/standalone/`.

A multi-stage `Dockerfile` builds a static binary into `alpine:3.20` and exposes `8013`. Container deploys must set listen to `0.0.0.0:8013` (flag or env) if the port should be reachable outside the container.

## Usage

Config is **required**. Missing `-config` / `COFISWARM_SLOT_MANAGER_CONFIG` exits immediately:

```text
slot-manager: no endpoints config — pass -config or set COFISWARM_SLOT_MANAGER_CONFIG
```

Start (example roster; nothing listening on the example’s `:8080`):

```bash
./bin/cofiswarm-slot-manager -listen 127.0.0.1:18013 -config configs/endpoints.example.json
```

```bash
curl -sS http://127.0.0.1:18013/healthz
# ok

curl -sS http://127.0.0.1:18013/v1/endpoints
# {"endpoints":[{"endpoint_id":"example","engine":"llama","host":"127.0.0.1","port":8080,...}]}

curl -sS http://127.0.0.1:18013/api/pressure
# [{"port":8080,...,"ok":false,"usage":null,...,"endpoint_id":"example","error":"..."}]

curl -sS -X POST http://127.0.0.1:18013/api/pressure/evict
# {"error":"no reachable llama endpoint to evict (unreachable: example)","ok":false}   # HTTP 503

curl -sS -X POST http://127.0.0.1:18013/api/pressure/evict \
  -H 'Content-Type: application/json' -d '{"endpoint_id":"nope"}'
# {"error":"unknown endpoint_id nope","ok":false}   # HTTP 404
```

Same config via env:

```bash
COFISWARM_SLOT_MANAGER_CONFIG=configs/endpoints.example.json \
  ./bin/cofiswarm-slot-manager -listen 127.0.0.1:18013
```

Flags:

| Flag | Default | Meaning |
|------|---------|---------|
| `-listen` | `127.0.0.1:8013` | HTTP listen address (override with env below for `0.0.0.0:…`) |
| `-config` | _(required via flag or env)_ | Endpoints JSON path |
| `-bus` | off | Serve bus subjects instead of HTTP |
| `-nats` | `nats://127.0.0.1:4222` | NATS URL when `-bus` is set |

### Breaking change: listen default

Previously the default was `:8013` (all interfaces). It is now **`127.0.0.1:8013`**. To restore LAN/container binding:

```bash
./bin/cofiswarm-slot-manager -listen 0.0.0.0:8013 -config …
# or
SLOT_MANAGER_LISTEN=0.0.0.0:8013 ./bin/cofiswarm-slot-manager -config …
```

## Configuration

### Endpoints JSON

Resolved in order: `-config` flag, then `COFISWARM_SLOT_MANAGER_CONFIG`. Either must point at a readable file whose root object has an `endpoints` array. Shape (from `configs/endpoints.example.json`):

```json
{
  "endpoints": [
    {
      "endpoint_id": "example",
      "engine": "llama",
      "host": "127.0.0.1",
      "port": 8080,
      "names": ["agent-a", "agent-b"],
      "draft_max": 0
    }
  ]
}
```

`engine` values used in code: `"mlx"` selects the MLX probe; anything else is treated as llama.

There is **no YAML config file**. An old unused `configs/slot-manager.yaml.example` was removed; listen/auth/CORS are flags and environment variables only.

### Environment

| Variable | Effect |
|----------|--------|
| `COFISWARM_SLOT_MANAGER_CONFIG` | Endpoints JSON path if `-config` is empty |
| `SLOT_MANAGER_LISTEN` / `COFISWARM_SLOT_MANAGER_LISTEN` | Default HTTP listen address when `-listen` is not passed (else `127.0.0.1:8013`) |
| `SLOT_MANAGER_TOKEN` | When set, require `Authorization: Bearer …` on `/api/*` pressure and evict routes |
| `SLOT_MANAGER_CORS_ORIGIN` | When set, `Access-Control-Allow-Origin` on `/api/pressure` (and on evict only if the value is not `*`) |
| `COFISWARM_ENDPOINT_HOST` | After load, rewrite **every** endpoint `host` (e.g. `host.docker.internal` for container→host inference) |
| `COFISWARM_KVPOOL_URL` | Base URL of kvpool; when set, starts the pressure→evaluate→evict control loop (default interval 10s) |
| `COFISWARM_CONTROL_INTERVAL_SECS` | Positive integer seconds for that loop’s tick interval |
| `COFISWARM_BRIDGE_URL` | When set (HTTP mode), announce presence as `slot-manager` via the observer HTTP bridge |
| `COFISWARM_ZMQ_PUBLISH_ADDR` | Read by the observer SDK: when set (e.g. `tcp://zmq-bridge:5556`), presence uses native ZMQ PUB instead of the HTTP bridge |

Nothing is read from or written under `/etc/cofiswarm`, `/var/lib/cofiswarm`, or `/var/log/cofiswarm`.

## Status / limitations

- **Eviction is implemented** (not a stub): unit tests drive a fake llama server and assert real `POST …/slots/{id}?action=erase` traffic. All-erase-failure returns HTTP 502 / `ok: false`.
- **MLX pressure is reachability-only** (always `usage: 0` when `/v1/models` succeeds). Eviction and the auto control loop skip MLX.
- **Control loop, NATS bus mode, and bridge/ZMQ presence** are wired in `cmd/…/main.go` and covered by unit tests for control/bus/kvclient handlers; end-to-end runs against live kvpool, NATS, or a real llama.cpp server were not required for this package’s unit suite.
- **`docs/runbook.md`** describes the **legacy C++ Swarm Matrix** agent→slot→coordinator topology; it is not an ops runbook for this Go binary.
- **`legacy/cpp/`** is reference material from the old coordinator path, not built by this Makefile.

## License

Apache License 2.0. See [LICENSE](LICENSE). Copyright 2026 Bret Kuhne, Coficube LLC.
