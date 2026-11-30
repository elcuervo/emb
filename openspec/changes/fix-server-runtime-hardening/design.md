# Design

## Context

See proposal.md — Why. `bounded.Map.GetOrCreate` registers a `pendingCall`, runs `create` unlocked, then publishes and closes `done`; any panic in `create` skips the publication while the dispatcher's new `recover` swallows the panic at the request boundary. `Cache.evict` loops while `curBytes > max` and ignores `evictTailLocked`'s nil return; the previous implementation guarded the loop with `ll.Len() > 0`. `Server.Addr` reads `s.ln`, written by `listen()`. `acquireWaiter` runs before the `maxWaiters` check, and only the release closure returns a waiter to the pool. `recordPanic` logs and increments `s.panics`, which no endpoint reads.

## Goals / Non-Goals

**Goals:**
- No failure path can park a caller forever.
- Observability that the spec can name truthfully.

**Non-Goals:**
- A telemetry event with model attribution; the dispatcher does not know the model at the panic boundary, and the resolved model lives inside the handler.
- Retry policy for a panicking compile; the next request retries, which is the existing contract for an error.

## Decisions

- **Deferred publication around `create`.** Run `create` inside a closure whose `defer` recovers, converts the panic to an error, and performs the same publish-and-close as the normal path. Waiters receive that error; the pending entry is deleted so the next call retries. The recovered value never escapes to the dispatcher's recover.
- **Stop eviction on an empty cache.** Check `evictTailLocked`'s return in the loop and return when it is nil, restoring the old guard's behaviour without relying on accounting being perfect.
- **Publish the address atomically.** Store `ln.Addr().String()` in an `atomic.Pointer[string]` (or a mutex-guarded string) when the listener is bound; `Addr` reads it and falls back to the configured address. Keeps the documented `go Start()` pattern race-free.
- **Return the waiter on every refusal.** `waiterPool.Put(w)` before returning `ErrBusy`; the channel is empty on that path.
- **Surface the panic count in `INFO`.** Add `panics` to the server section built by `infoSnapshot`; the requirement says "logged with the command name and counted where an operator can read it", which is exactly that. Model context is dropped from the requirement because it is not available where the panic is caught.
- **Restore the `FlushModel` counter behaviour.** A flush that matched nothing still counts as a flush, as it did before the rewrite; no test or doc pinned the other behaviour.

## Risks / Trade-offs

- Recovering inside the single-flight turns a panic into a normal compile error for that key → the next request retries; a deterministic panic repeats per request, which is better than a permanent hang.
- Exposing `panics` in `INFO` is a new field → additive; INFO sections are key-value lines, no client parses a fixed set.
- The atomic address adds one indirection to `Addr` → negligible; it is called by tests and operators, not on the request path.

## Migration Plan

No configuration change. On restart, panic counts begin at zero, as all counters do.
