# Design

## Context

See `proposal.md` — Why. The hot path allocates a waiter and a `Once` per admission, a connection wrapper and two lowercased command copies per command, per-request result channels, and per-batch slices. The cache uses one mutex for hits, eviction, and snapshot traversal.

## Goals / Non-Goals

**Goals:**
- Remove avoidable allocations from the command and admission paths.
- Keep cache hits responsive while a snapshot runs.
- Make a regression visible in a benchmark.

**Non-Goals:**
- Changing cache semantics, eviction policy, or reply format.
- Micro-optimizing ORT calls that are dominated by inference.

## Decisions

- **Reuse the admission waiter** by pooling it or embedding it in the request object; the `Once` is reset per grant. Alternative: allocate per run — rejected, it is pure churn.
- **Wrap each connection once** at accept time and match the command with `bytes.EqualFold`, removing the two lowercased copies. Keep the fork's mux behaviour unchanged.
- **Snapshot without the mutation lock**: copy under a short lock or shard the cache, then traverse the copy. Alternative: hold the lock — rejected, it stalls every hit for O(entries).
- **Skip the pooling fan-out below a threshold** (for example, batches smaller than `GOMAXPROCS`), and reuse input buffers where ORT's lifetime allows.
- **Add allocation benchmarks** for a cache-hit command and an admitted run; assert a budget in the existing benchmark harness rather than a new framework.

## Risks / Trade-offs

- `sync.Pool` retention can look like a leak → bound the pool and document it.
- Snapshot copying doubles memory for the copy duration → copy in chunks or shard, and test at the maximum entry count.
- Sharding changes eviction order → keep a global LRU or document the shard-local policy; do not silently change hit-rate semantics.
- Buffer reuse across ORT calls is only safe when the session copies or the run is complete → verify with the existing zero-copy tests.

## Migration Plan

No config or wire change. Ship behind the existing benchmarks; revert any decision whose budget assertion regresses.
