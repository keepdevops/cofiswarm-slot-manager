# cofiswarm-slot-manager

HTTP (and optional NATS bus) sidecar that snapshots KV / slot pressure on configured llama.cpp and MLX inference endpoints and performs real KV slot eviction.

Part of [Cofiswarm](https://keepdevops.github.io/cofiswarm-desktop/). Author: Bret Kuhne, Coficube LLC.

## What it does

Given a JSON roster of inference endpoints (`endpoint_id`, `engine`, `host`, `port`, …), the process:

1. **Probes pressure**
   - `engine: "llama"` (default): `GET /props` and `GET /slots` on the server; derives usage from KV tokens used vs `n_ctx × slots`.
   - `engine: "mlx"`: reachability only via `GET /v1/models`. A reachable MLX server reports `ok: true` with **zero** usage (mlx_lm.server exposes no KV slot metrics).
2. **Evicts KV slots** on llama servers with `POST /slots/{id}?action=erase` (best-effort per slot). MLX endpoints are skipped (no KV slots).
3. Optionally runs a **control loop** when `COFISWARM_KVPOOL_URL` is set: periodically snapshots pressure, asks cofiswarm-kvpool `POST /v1/evaluate`, and evicts when the policy returns auto-clear or proactive-evict.
4. Optionally serves the same pressure/evict logic on the observer NATS bus (`-bus`) under `swarm.observer.slots.pressure` / `swarm.observer.slots.evict`.

HTTP routes (default listen `:8013`):

| Route | Method | Behavior |
|-------|--------|----------|
| `/healthz` | GET | Liveness (`ok`) |
| `/api/pressure` | GET | JSON array of per-endpoint pressure entries |
| `/api/pressure/evict` | POST | Evict all llama endpoints, or one when body is `{"endpoint_id":"..."}` |
| `/v1/endpoints` | GET | Loaded roster |

This repo is a self-supporting Go module of the larger Cofiswarm Go application (sidecar alongside dispatch, kvpool, modes, etc.). Deployment typically renders the endpoint roster for the model servers the host actually runs; `configs/endpoints.example.json` documents the shape. Legacy C++ coordinator pressure/evict sources remain under `legacy/cpp/` for reference.

## Requirements

- Go **1.25** (see `go.mod`)
- Network access to pull module deps (`github.com/keepdevops/cofiswarm-observer-sdk` and its transitive NATS/ZMQ clients)
- For useful pressure/evict: reachable llama.cpp servers that expose `/props`, `/slots`, and `/slots/{id}?action=erase`
- Optional: a running NATS broker for `-bus`; cofiswarm-kvpool for the control loop; cofiswarm-zmq-bridge URL for observer presence

## Install / build

```bash
make build
# → bin/cofiswarm-slot-manager
```

`make test` rebuilds the binary and checks the XDG-shaped standalone layout under `test/standalone/`. Unit tests:

```bash
go test ./...
```

A multi-stage `Dockerfile` builds a static binary into `alpine:3.20` and exposes `8013`; this environment had no Docker daemon, so that image was not built here.

## Usage

Config is **required**. Missing `-config` / `COFISWARM_SLOT_MANAGER_CONFIG` exits immediately:

```text
slot-manager: no endpoints config — pass -config or set COFISWARM_SLOT_MANAGER_CONFIG
```

Start (example roster; nothing listening on the example’s `:8080`):

```bash
./bin/cofiswarm-slot-manager -listen :18013 -config configs/endpoints.example.json
```

Verified against that process:

```bash
curl -sS http://127.0.0.1:18013/healthz
# ok

curl -sS http://127.0.0.1:18013/v1/endpoints
# {"endpoints":[{"endpoint_id":"example","engine":"llama","host":"127.0.0.1","port":8080,...}]}

curl -sS http://127.0.0.1:18013/api/pressure
# [{"port":8080,...,"ok":false,"usage":null,...,"endpoint_id":"example"}]

curl -sS -X POST http://127.0.0.1:18013/api/pressure/evict
# {"error":"no reachable llama endpoint to evict (unreachable: example)","ok":false}   # HTTP 503

curl -sS -X POST http://127.0.0.1:18013/api/pressure/evict \
  -H 'Content-Type: application/json' -d '{"endpoint_id":"nope"}'
# {"error":"unknown endpoint_id nope","ok":false}   # HTTP 404
```

Same config via env (also verified):

```bash
COFISWARM_SLOT_MANAGER_CONFIG=configs/endpoints.example.json \
  ./bin/cofiswarm-slot-manager -listen :18013
```

Flags:

| Flag | Default | Meaning |
|------|---------|---------|
| `-listen` | `:8013` | HTTP listen address (HTTP mode) |
| `-config` | _(required via flag or env)_ | Endpoints JSON path |
| `-bus` | off | Serve bus subjects instead of HTTP |
| `-nats` | `nats://127.0.0.1:4222` | NATS URL when `-bus` is set |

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

### Environment

| Variable | Effect |
|----------|--------|
| `COFISWARM_SLOT_MANAGER_CONFIG` | Endpoints JSON path if `-config` is empty |
| `COFISWARM_ENDPOINT_HOST` | After load, rewrite **every** endpoint `host` (e.g. `host.docker.internal` for container→host inference) |
| `COFISWARM_KVPOOL_URL` | Base URL of kvpool; when set, starts the pressure→evaluate→evict control loop (default interval 10s) |
| `COFISWARM_CONTROL_INTERVAL_SECS` | Positive integer seconds for that loop’s tick interval |
| `COFISWARM_BRIDGE_URL` | When set (HTTP mode), announce presence as `slot-manager` via the observer bridge |

Nothing is read from or written under `/etc/cofiswarm`, `/var/lib/cofiswarm`, or `/var/log/cofiswarm`. The binary does **not** load `configs/slot-manager.yaml.example` (that file is unused sample YAML).

## Status / limitations

- **Eviction is implemented** (not a stub): unit tests drive a fake llama server and assert real `POST …/slots/{id}?action=erase` traffic. Against the example config with no server on `:8080`, live calls correctly report unreachable / HTTP 503.
- **MLX pressure is reachability-only** (always `usage: 0` when `/v1/models` succeeds). Eviction skips MLX.
- **Control loop, NATS bus mode, and bridge presence** are wired in `cmd/…/main.go` and covered by unit tests for control/bus handlers; end-to-end runs against live kvpool, NATS, or zmq-bridge were not exercised in this README pass.
- **`internal/kvclient`** has no dedicated tests (thin HTTP client to kvpool `/v1/evaluate`).
- **`docs/runbook.md`** describes broader Swarm Matrix architect/slot topology; it is not an ops runbook for this binary alone.
- **`legacy/cpp/`** is reference material from the old coordinator path, not built by this Makefile.

## License

Apache License 2.0. See [LICENSE](LICENSE). Copyright 2026 Bret Kuhne, Coficube LLC.
