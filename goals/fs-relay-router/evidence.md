# Evidence: fs-relay-router phase 1: stateless read-only reverse proxy

Verdict: PASS

## What Was Built

- **CLI & flags** (`cmd/fs-relay/update.go`, `cmd/fs-relay/cli.go`, `cmd/fs-relay/router.go`): `fs-relay router` subcommand with `-listen`, repeatable `-backend`, `-token`/`-token-file`, `-backend-token`/`-backend-token-file`, `-health-cooldown`, `-backend-timeout`, and `-half-flow-ttl`.
- **Pool, passive health & half-flow safeguards** (`cmd/fs-relay/router_pool.go`, `docs/routing-affinity.md`): round-robin selection with transport retry for `/http/{ns}/{path...}`, passive cooldown with fail-open when all backends are down, no long-lived IP/session stickiness, short-window half-flow tracking bound to server-signed client IDs, and fixed per-client half-flow budget returning `429 Too Many Requests`.
- **Read-only guard & inspected 101 streams** (`cmd/fs-relay/router.go`, `cmd/fs-relay/router_stream.go`): default-deny allowlist returning wire `EROFS` across `POST /fs/{ns}`, `GET /ws/{ns}`, and `GET /raw/{ns}` (blocking mutations, `fsync`, write-flag `open` via `wire.Open*`, `access(W_OK)`, unknown methods, and `RawWrite` with payload drain), `GET /healthz` (`200`/`503`), and graceful shutdown.
- **Client `Fsr-Client` pairing** (`internal/client/ws.go`, `internal/client/client.go`, `internal/client/raw.go`, `cmd/fs-relay-bind/main.go`): `Socket.ID()`, `Client.ID()`, and `DialRawWithClient` send the server-signed client ID in `Fsr-Client` on `/raw/{ns}` upgrades; multi-backend router returns `501` if omitted so older clients fall back safely.
- **Docs & changelog**: `docs/routing-affinity.md`, `SPEC.md`, `ROADMAP.md`, `README.md`, and `docs/changelog.d/fs-relay-router.md`.

## Command Outputs

- `just lint`: exit 0 (`gating="0"`)
- `just complexity cmd/fs-relay`: all new/touched functions <= ccx 14 (bar 15)
- `just complexity internal/client`: all touched functions <= ccx 5 (bar 15)
- `just complexity cmd/fs-relay-bind`: all touched functions <= ccx 9 (bar 15)
- `just verify`: exit 0 (`gofmt -l .`, `go vet ./...`, `go test ./...`, `go test -race ./...`, `GOOS=darwin GOARCH=arm64/amd64 CGO_ENABLED=0 go vet ./...`)

## Acceptance Criteria Proof

- **A1**: `TestRouterParseFlags`, `TestRouterHTTPDistributionAndFailover`
- **A2**: `TestRouterHTTPDistributionAndFailover`, `TestRouterSameIPDistributionAndRawPairing`
- **A3**: `TestRouterHalfFlowBudgetAndExpiry`
- **A4**: `TestRouterReadOnlyEnforcement` (POST, WS, and Raw with subsequent reads on same connections)
- **A5**: `TestRouterSeparateBackendToken`, `TestRouterHTTPDistributionAndFailover`, `TestRouterSameIPDistributionAndRawPairing`
- **A6**: `docs/routing-affinity.md`, `SPEC.md`, `ROADMAP.md`, `README.md`, `docs/changelog.d/fs-relay-router.md`
- **A7**: `just verify`, `just lint`, `just complexity` all exit 0

## Memory Writes

```json
{
  "schema": "sila/memory-writes/v1",
  "goal_slug": "fs-relay-router",
  "prime": {"ran": true},
  "recall": [
    {"query": "reverse proxy websocket raw hijack", "matches": 3},
    {"query": "client signed id half flow 429", "matches": 1}
  ],
  "memos": [],
  "lessons": [],
  "cases": [{"id": "fact_de7bc8d5"}],
  "facts_verify": {"exit_code": 0},
  "handoff": {"id": "hoff_e806202ee14c"}
}
```
