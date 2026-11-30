# Design

## Context

See `proposal.md` — Why. The dispatch closure has no `recover`; the only `recover` in the tree is the telemetry exporter. `bounded.Map.GetOrCreate` compiles Lua under the map lock. `Server.Close` does not wait for active work, unlike `Shutdown`.

## Goals / Non-Goals

**Goals:**
- One request's panic cannot stop the process.
- Script compilation does not serialize unrelated cache misses.
- Every exported close path waits for live work.

**Non-Goals:**
- Recovering panics outside the request boundary (startup, main).
- Changing the script cache key or eviction policy.

## Decisions

- **Recover at the dispatch boundary.** A deferred `recover` in the request handler converts a panic into an error reply and a telemetry event; the connection stays usable or is closed cleanly. Alternative: a global `recover` in `main` — rejected, it loses the process.
- **Compile outside the lock with per-key single-flight.** A miss compiles without holding the map lock; concurrent misses for the same SHA share one compile. Alternative: a bigger lock — rejected, it is the contention.
- **Make `Close` wait** using the same active-work waitgroup `Shutdown` already uses, with the shutdown timeout as the bound. Alternative: document `Close` as unsafe — rejected, an exported method should not close resources under live work.
- **Record panics with command and model context** through the existing telemetry exporter, and test that the server keeps serving.

## Risks / Trade-offs

- Recovering a panic can hide a bug → always emit telemetry and keep the stack in the log; the recovery is containment, not a fix.
- Single-flight adds a small map of in-flight compiles → bound it and clean up on completion.
- `Close` blocking on a stuck request → honour the shutdown timeout and return an error rather than hanging forever.

## Migration Plan

No wire change. Ship the recovery and close-wait together, then the compile change; each is independently testable.
