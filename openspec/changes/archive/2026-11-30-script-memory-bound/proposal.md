# Proposal

## Why

`EMB.EVAL`/`EMB.EVSHA` are ordinary commands on a default listener (`:6379`, no password), and their sandbox bounds tensor allocation only. `openSandboxLibs` keeps `string` and `table` (`internal/script/engine.go:133-148`), while the element budget is charged only by tensor host calls (`internal/script/host.go:29-63`). A script such as `string.rep("x", 1<<30)` allocates until the process dies; the 30 s deadline (`engine.go:24`) does not cap memory. Separately, the script lease wait ignores context: `pool.Acquire()` (`internal/permit/pool.go:61-72`) blocks on `cond.Wait` before `runNamedAdmitted` (`internal/registry/registry.go:257-263`), so neither `admission_timeout` nor the Lua deadline can interrupt it.

## What Changes

- Add a memory budget to script evaluation that covers plain Lua data (strings, tables), not just tensors, and fails the request before the process can be driven to OOM.
- Keep the existing tensor-element budget and wall-clock deadline; the three bounds compose, and exceeding any one fails only that request.
- Make the script session lease context-aware: acquire with a context and release with `defer`, so an expired deadline or cancelled request cannot outlive its bound.
- Add tests for a large `string.rep`, a growing table, and a lease wait that is abandoned at the deadline.
- Correct `docs/scripting.md:193-197` to describe the memory bound and its default.

## Capabilities

### New Capabilities

None.

### Modified Capabilities

- `script-eval`: each evaluation SHALL be bounded in memory for plain Lua data as well as tensors.
- `script-resource-lifecycle`: a script evaluation's wait for a session lease SHALL honour its deadline and cancellation.

## Impact

- `internal/script/engine.go`, `internal/script/host.go`, `internal/script/compiler.go`
- `internal/permit/pool.go`, `internal/registry/registry.go`
- `internal/server/script.go` (deadline wiring)
- `docs/scripting.md`
- Default-open deployments become OOM-safe; no command syntax or reply-shape change.
