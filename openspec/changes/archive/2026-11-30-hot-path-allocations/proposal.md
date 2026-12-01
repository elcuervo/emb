# Proposal

## Why

The request path allocates on every command and every inference run even where nothing varies: a fresh `budgetWaiter` plus `sync.Once` per admission (`internal/permit/budget.go:86-101`), a fresh `countingConn` and two `strings.ToLower` calls per command (`internal/server/server.go:466,512`; fork `redcon.go:1318`), a per-request result channel (`pool.go:263`), and per-batch `deads`/`all`/`offsets` slices. The cache serializes all traffic behind one mutex and walks the entire LRU under it for a snapshot (`server.go:205-223,389-403`). These are small individually, but they sit at the front of a path that advertises 125k cache-hit req/s.

## What Changes

- Reuse the admission waiter and its `Once` across runs instead of allocating per grant.
- Wrap each connection once and match the command name case-insensitively without allocating two lowercased copies.
- Make cache snapshots not hold the mutation lock for O(entries): copy or shard, and add a hit-path lock that is not shared with snapshot traversal.
- Skip the `GOMAXPROCS` pooling fan-out for small batches, and reuse input-tensor buffers where the ORT lifetime permits.
- Add allocation assertions or benchmarks for the command and inference hot paths so a regression is visible.

## Capabilities

### New Capabilities

None.

### Modified Capabilities

- `inference-performance`: the hot path SHALL keep per-command and per-run allocations bounded, with a benchmark that detects regressions.
- `lru-cache`: a snapshot SHALL not stall cache hits or evictions for the duration of a full traversal.

## Impact

- `internal/permit/budget.go`
- `internal/server/server.go`, `internal/server/cache.go`
- `internal/pipeline/pool.go`, `internal/pipeline/batcher.go`, `internal/pipeline/pooling.go`
- `internal/onnx/runtime.go`
- `internal/server/script_bench_test.go`, `internal/pipeline/*_bench_test.go`
- No reply-shape or configuration change.
