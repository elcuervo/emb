# Proposal

## Why

The sidekick's fleet payload carries aggregate request/token rates, one pooled p95, five minutes of those three series, membership counts, and one advice sentence. The signals that answer "add nodes, rebalance, or fix one host" are computed inside `internal/embtop` (`fleetCPUHeadroom`, the skew signal, binding kinds, the first node) but never exposed; `buildSnapshot` computes fleet error rate, active requests and connections and then serializes none of them; and fleet rows hide per-node p95, CPU, cache and error values already present in the snapshot.

## What Changes

- Add fleet `err_rate`, `active` and `conns` (already computed by `FleetTotals` and discarded).
- Add structured fleet headroom: aggregate percent, minimum node, uniform-low flag, reporting-node count, per-node percent, and a five-minute series.
- Add fleet saturation: active requests, CPU admission waiters and timeouts, session busy/total, and a five-minute series.
- Add fleet skew: per-node share, an imbalance ratio against peers, the busiest node, and a five-minute series, with the existing settled/`FleetSkewDegraded` guards.
- Expose binding-resource counts and the first node as structured fields, and distinguish unreachable, stale and orphaned membership.
- Enrich fleet rows with p95, CPU, cache hit, error rate, reason, and the full health signal list.
- Change no collector, endpoint, or `internal/embtop`/server behavior; all values aggregate per-node data already polled.

## Capabilities

### New Capabilities

None.

### Modified Capabilities

- `emb-web-monitor`: the fleet overview gains structured headroom, saturation, skew, binding, membership and per-row diagnostic data.

## Impact

- `cmd/emb-sidekick/snapshot.go`: `fleetSnapshot`/`fleetPoint`, `buildSnapshot`, `record`.
- `cmd/emb-sidekick/assets/app.js` fleet view and membership rows; `cmd/emb-sidekick/*_test.go`.
- `internal/embtop/recommend.go`: export the existing headroom calculation so the fleet view reuses its threshold instead of copying it; no behavior change.
- Depends on no other change: saturation can aggregate `Point` fields directly from each sampler, and the node diagnostics change can expose the same fields separately.
- No changes to `internal/server`, wire fields, or `cmd/emb-top`.
