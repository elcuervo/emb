# Proposal

## Why

Seven tests pass without constraining the behavior they name, and two synchronization habits make the suite flaky or hang instead of failing:

- `TestBatch…DistributesEmbeddingsToRightRequests` asserts only per-reply embedding counts, never which request got which slice — a wrong `offsets[i]` ships green.
- `TestBudgetAdmitsOversizedRunAlone` fires a `select … default` before the spawned goroutine can queue, so the concurrency it claims to check never happens.
- `readRESP` is one untimed 4096-byte `Read` used ~148 times; a split reply hangs the package until the 10-minute timeout, and the file itself documents replies that exceed one read.
- Server tests synchronize on `go ListenAndServe()` + `time.Sleep(50ms)` and discard the serve error, so a bind failure surfaces as a dial error.
- `mustAcquire` calls `t.Fatalf` from spawned goroutines, which blocks the test instead of failing it.
- One wall-clock test (10 ms sleeps, 60 ms bound) remains in the file the project requires to stay gate-based, and a 20 ms sleep orders a dispatch assertion.
- `EMB.MULTI … VALUES` overflow (null tail) has no test; only BLOB truncation does.

## What Changes

- Rewrite the distribution test with one result channel per request and assert the exact slice each request receives.
- Gate the permit test on an observable waiter before asserting non-admission.
- Delegate `readRESP` to the existing framed `readRESPComplete` helper (extend it for RESP3 `_`), keeping a deadline.
- Replace sleep-based readiness with the existing `waitFor`/dial-retry helper and assert the serve error once.
- Return `(release, err)` from `mustAcquire` and fail from the test goroutine.
- Delete the wall-clock subtest; gate the dispatch ordering on an observable waiter.
- Add the `EMB.MULTI … VALUES` overflow test.

Test-only: no production behavior or spec changes.

## Capabilities

### New Capabilities

None.

### Modified Capabilities

None. `.openspec.yaml` sets `skip_specs: true`.

## Impact

`internal/pipeline/batcher_budget_test.go`, `internal/permit/budget_test.go`, `internal/registry/dispatch_test.go`, `internal/server/server_test.go`, `internal/server/resp3_test.go`.
