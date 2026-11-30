# Tasks

## 1. Single-flight release

- [x] 1.1 Wrap `create` in `GetOrCreate` with a recovering closure that publishes an error and still deletes the pending entry and closes `done`; verify a test where `create` panics leaves a later `GetOrCreate` for the same key running `create` again.
- [x] 1.2 Replace the sleep-based waiter tests with an arrival handshake and assert waiters receive the panic's error; verify the tests fail against the pre-fix code and pass under `-race`.

## 2. Cache eviction

- [x] 2.1 Stop `Cache.evict` when `evictTailLocked` returns nil; verify a test that raises `curBytes` above the budget with an empty cache completes a `Set` instead of hanging (guard the test with a timeout).
- [x] 2.2 Restore the `FlushModel` no-match counter increment; verify a test asserts `Flushes` grows for a flush that removed nothing.

## 3. Address and admission

- [x] 3.1 Publish the bound address atomically and have `Addr` read it; verify `go srv.Start(); srv.Addr()` returns the assigned port under `go test -race`, and `TestAddrBeforeStart` still passes.
- [x] 3.2 Return the waiter to the pool on the `ErrBusy` path; verify `TestBudgetFastPathAllocations` still holds and add a refusal case that allocates no waiter past the first.

## 4. Panic observability

- [x] 4.1 Add `panics` to the `INFO` server section and a test that reads it after a contained panic; verify the reply contains `panics:1`.
- [x] 4.2 Extend the fault-containment test to panic on an admitted inference command with a concurrency cap, then assert the next admitted request succeeds and the active count returns to zero; verify it fails if the accounting defer is skipped.
