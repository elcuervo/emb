# Proposal

## Why

Five failure paths in this change set can wedge or race the server: a panic inside the new single-flight `create` leaves the pending entry in place with an entry that is never closed, so every later request for that script blocks forever; the rewritten `Cache.evict` no longer stops when the cache is empty; `Server.Addr` reads the listener without synchronisation while its own doc advertises `go Start()`; an admission refused at the waiter bound allocates a pooled waiter it never returns; and the new panic requirement promises telemetry with model context that does not exist.

## What Changes

- A panic inside a single-flight create releases its waiters and removes the in-flight record, so a later request retries instead of hanging.
- Cache eviction stops when no entry remains, even if byte accounting says otherwise.
- The bound address is published through a synchronised field.
- A refused admission returns its waiter to the pool.
- A panic is logged with the command and counted in `INFO`'s server section; the requirement states that, instead of claiming a telemetry event with model context.
- `FlushModel` with no matching entries counts the flush again, as before.

## Capabilities

### New Capabilities

None.

### Modified Capabilities

- `script-resource-lifecycle`: a compile that panics releases its waiters and permits a retry.
- `lru-cache`: eviction always terminates.
- `server-lifecycle`: the bound address is observable without a data race.
- `server-connection-lifecycle`: panic observability matches what is recorded, and admission accounting is released on a panic.

## Impact

`internal/bounded/map.go`, `internal/bounded/map_test.go`, `internal/server/cache.go`, `internal/server/server.go`, `internal/server/fault_containment_test.go`, `internal/server/info` (server section), `internal/permit/budget.go`.
