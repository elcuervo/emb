# Tasks

## 1. Make the assertions real

- [x] 1.1 Rewrite `TestBatch…DistributesEmbeddingsToRightRequests` with one result channel per request and assert each request receives exactly its own slice (distinct bytes per slot); verify it fails when `offsets` are swapped (`go test ./internal/pipeline/ -run 'Distributes'`)
- [x] 1.2 Gate `TestBudgetAdmitsOversizedRunAlone` on an observable waiter (`waitBudgetQueue`) before asserting non-admission; verify it fails if the gate admits the narrow run (`go test ./internal/permit/ -run 'Oversized'`)
- [x] 1.3 Return `(release, err)` from `mustAcquire` and fail from the test goroutine; verify a deliberately failing case reports the error instead of timing out

## 2. Remove timing dependence

- [x] 2.1 Replace `go ListenAndServe()` + `time.Sleep(50ms)` readiness with a bounded dial retry and assert the serve error once; verify `go test ./internal/server/ -run 'Config|INFO' -count=5` is stable
- [x] 2.2 Delegate `readRESP` to the framed `readRESPComplete` (with deadline) and extend it for RESP3 `_`; verify the RESP3 suite (`go test ./internal/server/ -run 'RESP3'`)
- [x] 2.3 Delete the wall-clock subtest in `batcher_budget_test.go:454-472` and gate the dispatch-ordering sleep in `registry/dispatch_test.go` on an observable waiter; verify both packages pass with `go test ./internal/pipeline/ ./internal/registry/`

## 3. Close the missing case

- [x] 3.1 Add an `EMB.MULTI … VALUES` overflow test asserting the null tail; verify it fails if the tail is omitted (`go test ./internal/server/ -run 'MULTI.*Value'`)

## 4. Integration

- [x] 4.1 Run `go test ./internal/pipeline/ ./internal/permit/ ./internal/registry/ ./internal/server/ -count=1` and the same with `-race` inside `nix develop`, verifying the suite finishes without hangs or flakes
