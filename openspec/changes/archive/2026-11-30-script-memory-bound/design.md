# Design

## Context

See `proposal.md` — Why. `runProto` already carries a tensor-element budget and a 30 s deadline through the Lua context. Plain `string`/`table` data is charged nothing. The script session lease uses `permit.Pool.Acquire`, whose `cond.Wait` has no context.

## Goals / Non-Goals

**Goals:**
- A single evaluation cannot drive the process out of memory through plain Lua data.
- A queued evaluation cannot outlive its deadline.
- Normal scripts see no behaviour change.

**Non-Goals:**
- A general-purpose Lua allocator rewrite.
- CPU instruction accounting beyond the existing deadline.

## Decisions

- **Charge super-linear allocators at the library boundary.** `string.rep`, `string.format`, and the table-mutating helpers are the primitives that turn a small input into an arbitrary allocation. Wrap the curated `string`/`table` tables with versions that charge the evaluation's memory budget before allocating. Alternative: a `gopher-lua` allocator hook — unavailable upstream, so rejected without forking.
- **Bound the linear paths with the existing deadline plus a per-evaluation op budget.** Concatenation and table growth allocate per instruction; an instruction budget converts them into a bounded number of bounded allocations. The deadline remains the wall-clock backstop.
- **Keep the tensor budget separate.** Tensor elements are charged in `host.go`; memory bytes are charged in the library wrappers. One context carries both, so a script cannot trade one for the other.
- **Context-aware lease.** Add `AcquireContext(ctx)` to `permit.Pool` using a channel-based waiter (or a condition with a cancellation watcher) and release with `defer`. Alternative: poll `Acquire` in a goroutine — rejected, it leaks a waiter on cancellation.
- **Fail the request, not the process.** Exceeding any bound returns an execution error through the existing error path.

## Risks / Trade-offs

- Wrapper overhead on hot scripts → only the curated library functions are wrapped; `emb.*` host calls are untouched.
- An op budget can reject a legitimate long-running script → make it configurable and document the default.
- A missed allocation path (e.g., a new stdlib function) reopens the hole → cover the curated surface with a test that enumerates the exposed functions.

## Migration Plan

No config change is required. Existing scripts that stay within the default budget behave identically; operators can raise the budget per server.
