# Tasks

## 1. Bound plain Lua memory

- [x] 1.1 Add a per-evaluation memory budget to the evaluation context and charge it in the curated `string` and `table` wrappers; verify with tests for `string.rep` and table growth that each reply is an execution error.
- [x] 1.2 Add a per-evaluation operation budget for linear allocation paths, and verify a long growth loop fails without growing the process unboundedly.
- [x] 1.3 Make the budget configurable with a documented default, and verify the config test rejects a negative value.

## 2. Bound the lease wait

- [x] 2.1 Add `AcquireContext(ctx)` to `permit.Pool` and release with `defer`; verify a test where the context expires while every session is leased returns without acquiring.
- [x] 2.2 Wire the script deadline into the lease acquisition, and verify an evaluation cannot outlive its deadline while queued.

## 3. Prove normal scripts are unaffected

- [x] 3.1 Add a server-level test that concurrent normal scripts still succeed while an oversized script is rejected, and verify `go test ./internal/server/ ./internal/script/ ./internal/permit/` passes.
- [x] 3.2 Update `docs/scripting.md` with the memory bound and its default, and verify the documented default matches the config value.

## Workflow follow-up

- Archive the change after the memory bound is exercised against the GLiNER fixture.
