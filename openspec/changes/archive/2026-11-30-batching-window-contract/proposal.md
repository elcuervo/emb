# Proposal

## Why

`smart-batching` requires a configurable timeout window ("SHALL wait at most 5ms before executing"). The implementation has no timer: `Batcher.timeout` is stored (`internal/pipeline/batcher.go:37,78`) and reported (`pool.go:292`), but `run()` selects only on `reqChan`/`workChan`/`done` (`batcher.go:294-322`). Batching is idle-flush only — the first request runs immediately and the queue is drained. Any positive `timeout` is therefore a boolean selecting the batcher instead of the worker pool, while `docs/configuration.md:152,475-478` and `EMB.INFO` promise a window. Bursts that arrive while the run loop is idle split into batch=1 runs.

## What Changes

- Implement the configured window in the batcher: after an idle-flush starts a batch, continue accepting queued requests until the window elapses or `max_batch`/`max_batch_tokens` is reached. Preserve idle-flush for a lone request.
- Keep `timeout: 0` as the worker-pool opt-out and keep the determinism-gated degradation unchanged.
- Make `EMB.INFO`/`EMB.STATS` and `embtop` advice report the effective window truthfully.
- Add deterministic tests for a 5 ms window (no wall-clock sleeps in assertions) and for lone-request latency.
- If the project instead decides the window is intentionally gone, amend `smart-batching`, `docs/configuration.md`, and the reporting to say so — but do not leave a knob that lies.

## Capabilities

### New Capabilities

None.

### Modified Capabilities

- `smart-batching`: the configured window SHALL be a real timer, or the capability SHALL be amended to describe the idle-flush-only behaviour and remove the tunable claim.

## Impact

- `internal/pipeline/batcher.go`, `internal/pipeline/pool.go`
- `internal/config/config.go` (comment and validation)
- `internal/embtop/advice.go`
- `docs/configuration.md`, `BENCHMARK.md`
- Throughput under burst-from-idle improves; single-request latency is unchanged when idle.
