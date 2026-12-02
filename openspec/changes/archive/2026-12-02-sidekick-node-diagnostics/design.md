# Design

## Context

See `proposal.md` for motivation. `cmd/emb-sidekick/snapshot.go` projects each sampler into `nodeSnapshot`/`modelSnapshot`; `point` is repeated for every history entry, while model and node detail are latest-only. `snapshot.storeSnapshot` halves history when a frame exceeds 8 MiB. `internal/embtop` already derives the values this change shows: `Point` carries throttle/steal, admission waiters/timeouts/wait, truncation, cache bytes and restore fields; `ModelPoint` carries cache entries/misses/evictions and cumulative phases; `Event` carries `Texts` and `PreprocessUs`; `Sampler.UncachedLatency` and `PathCounts` are the same helpers the advice uses.

## Goals / Non-Goals

**Goals:**
- Surface the measured diagnostics the advice already reasons about, without new polling or server fields.
- Keep the snapshot frame small and the existing unknown-versus-zero semantics.

**Non-Goals:**
- Changing `internal/embtop`, the EMB protocol, or the advice rules.
- Adding history series for every diagnostic; only existing rate series stay charts.
- Per-model or per-request dropped-input attribution (the server reports node-level counters only).

## Decisions

### Add a latest-only diagnostics object; do not extend `point`

`point` is serialized once per history entry per node, so new fields there cost `history × nodes`. Keep history shape stable and add `nodeSnapshot.Diagnostics`, `modelSnapshot.Diagnostics`, and event fields that appear only in the latest object. Node diagnostics: gate (waiters, timeouts, wait µs, budget enabled, peak tokens, allowance, allowance source), host (throttle periods/throttled periods/throttle µs/steal µs), cache (bytes, restore limit, headroom, skipped), dropped inputs (cumulative texts/pairs/images for commands over the per-command limit, plus window delta), and the path split (cached, reran, attributed, total, cached percent, uncached p50/p95/p99/n).

### Derive in Go, format in JS

Window deltas, uncached percentiles and per-run means are computed in the snapshot from the sampler, using the same helpers the advice uses (`PathCounts`, `UncachedLatency`, `PhaseSplit.MeanUs`). The browser only formats. This prevents the UI and the advice sentence from disagreeing about one poll, and keeps the JS branch-free for statistics.

### Unknown stays unknown

Every diagnostic uses pointer or `omitempty` fields and is populated only when the node reported the underlying counters. Node blocks render only when at least one field is present; a zero cache limit, absent CPU plan, or absent attribution yields no claim. Truncation is shown even when zero only if the node reports the counters, because zero there is meaningful.

### Placement: one diagnostics block, reuse existing patterns

- Node detail: a `Diagnostics` detail block with fact rows and one meter for admission waiters against the queue bound is avoided (the bound is server-internal); use numeric facts. Cache facts extend the existing "Cache traffic" block. Truncation appears as a fact row and an inline warning only when the window delta is positive. Execute-versus-cache latency joins the existing "Tail latency" block.
- Model detail: per-run phase means next to the existing cumulative rows; cache entries/current/max bytes in the cache block.
- Event body: text count beside cached texts, and preprocessing as its own phase.
- No new chart: eviction rate already exists in the point history if a chart is later wanted; this change adds the rate fact and occupancy.

### Host-pressure labels avoid false claims

Throttled/steal values are shown only when nonzero; allowance source is text (`scheduler/affinity`, cgroup, host), never color. This follows the existing rule that an idle node is not called starved.

## Risks / Trade-offs

- [Dense node page] → facts collapse into two blocks, not new sections; model detail already groups cache and phases.
- [Frame growth] → diagnostics are latest-only scalars, bounded per node/model; the 8 MiB shrink path still halves history.
- [Counter resets read as negative] → window deltas floor at zero like `embtop.delta`.
- [Older servers] → omitted fields render "Unavailable", and no dropped-input warning appears.
- [Per-run means divide by zero] → omit means when `runs == 0`.

## Migration Plan

- No schema or protocol change; rebuild the sidekick (assets embedded) and redeploy. Roll back by redeploying the previous binary.

## Open Questions

None.
