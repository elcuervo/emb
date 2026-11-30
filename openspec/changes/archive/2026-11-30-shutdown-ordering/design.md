# Design

## Context

See `proposal.md` — Why. Constraints: `Registry` guards `models` with one `RWMutex` and closes under the write lock through `closeOnce`; `ResolveReady` must not make a request wait on a load, so the load runs in a goroutine. `Server.Shutdown` drains `s.active` for `drainTimeout` and `cmd/emb` calls `reg.Close()` after it returns.

## Goals / Non-Goals

**Goals:** no session may be opened after the registry closes; no resource may be closed under a warm payload.

**Non-Goals:** making shutdown faster, or changing the drain timeout.

## Decisions

**Identity recheck instead of a new `closed` flag.** The load goroutine takes the read lock before `go` and, inside the lock, verifies `r.models[name] == entry` before loading. A closed registry has an empty map, so a late goroutine returns without touching ORT. This reuses the map `Close` already clears; a separate `closed` bool would duplicate that state.

**Join the warm to the existing drain.** `warmScriptsAsync` does `s.active.Add(1)`/`defer Done`, and `warmScripts` checks `s.shuttingDown` between payloads. `Shutdown` already waits on `s.active` before `reg.Close()`, so the ordering is fixed without touching `main.go`. Alternative rejected: waiting on the warm channel in `cmd/emb` — it bypasses the drain timeout.

**Stop between payloads, never mid-payload.** A running inference is allowed to finish (documented for admission); only the next payload is skipped. The drain timeout bounds the wait, and `main`'s timeout path already skips native cleanup, so no use-after-free is possible.

## Risks / Trade-offs

- [A payload longer than `drainTimeout`] → the existing timeout path exits without closing native resources; no teardown runs under the run.
- [The warm keeps running if shutdown is not requested] → unchanged: it still yields on client traffic.

## Migration Plan

None.
