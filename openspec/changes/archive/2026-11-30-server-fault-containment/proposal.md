# Proposal

## Why

A panic in one request currently takes down the process: the dispatch closure (`internal/server/server.go:459-535`) has no `recover`, and the only `recover` in the tree is the telemetry exporter (`internal/telemetry/exporter.go:161`). Script compilation holds the map lock while compiling up to 64 KiB of Lua (`internal/bounded/map.go:47-75`), serializing every cache miss globally. `Server.Close` (`server.go:672-691`) does not wait for active work, unlike `Shutdown`, so an embedder that closes the registry after it can close native resources under live inference.

## What Changes

- Recover panics at the request boundary: reply with an error, keep the process serving, and record the panic in telemetry.
- Compile Lua outside the map lock, with per-key single-flight so concurrent misses for one SHA compile once.
- Make `Server.Close` wait for active work like `Shutdown`, or make its contract explicit and tested; do not let it close native resources under live inference.
- Add tests: a panicking handler does not kill the server; concurrent unique script compiles do not serialize; `Close` waits for an in-flight request.

## Capabilities

### New Capabilities

None.

### Modified Capabilities

- `server-lifecycle`: closing a server SHALL NOT close resources under live work, through every exported close path.
- `server-connection-lifecycle`: a panic in one request SHALL fail that request, not the process.
- `runtime-quality-validation`: fault-containment and close-ordering paths SHALL have focused tests.

## Impact

- `internal/server/server.go`, `internal/server/shutdown.go`
- `internal/bounded/map.go`, `internal/script/compiler.go`
- `internal/telemetry/*` (panic event)
- No wire-format change.
