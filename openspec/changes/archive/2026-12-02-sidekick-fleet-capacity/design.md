# Design

## Context

See `proposal.md`. `buildSnapshot` already iterates every node's sampler, aggregates `FleetTotals`, and calls `FleetHealth`/`RecommendFleet`; `record` keeps up to 300 `fleetPoint`s. The headroom calculation and the 2.5× skew threshold already exist inside `internal/embtop` but are not part of the wire snapshot. Per-node share is currently recomputed in the browser.

## Goals / Non-Goals

**Goals:**
- Expose structured fleet capacity signals that answer add-nodes / rebalance / fix-one-host.
- Reuse the same thresholds the fleet advice uses, so the meter and the sentence cannot disagree.

**Non-Goals:**
- Cost forecasting, autoscaling, persistence, or alerting.
- Per-model or per-event duplication at fleet level.
- Changing `RecommendFleet` behavior or the advice text.

## Decisions

### Extend `fleetPoint` with capacity series; keep the fleet payload bounded

`fleetPoint` is already one per second and capped at 300. Add `err_rate`, `active`, `headroom_pct`, `waiters`, `sessions_busy`, `sessions_total`, `imbalance_ratio`. Keep per-node share in the membership rows (already derivable) rather than duplicating it per series. The five-minute window and the 8 MiB shrink logic are unchanged.

### Reuse the headroom rule from `internal/embtop`

Export the existing `fleetCPUHeadroom` as `FleetCPUHeadroom` and call it from both `RecommendFleet` and the sidekick. Alternatives considered: copy the 20% threshold into the sidekick (rejected: drift), or recompute an aggregate from raw points in JS (rejected: two sources of truth). Per-node headroom is a direct `1 - active/budget` derivation from the latest point and is shown only when `cpu_plan_known` and `budget > 0`.

### Name the minimum node, not only the average

Aggregate headroom can look healthy while one node is out; the fleet recommendation already selects a minority-bound or slow peer node. Surface `min_headroom_pct` with the node identity so the operator cannot be misled by the average. Label the meter "CPU-budget headroom" because batching and session limits can bind first.

### Skew uses the settled guard and the existing threshold

Compute per-node share and `max_share / mean_share` only once each node has at least two samples and the fleet has traffic; reuse `embtop.FleetSkewDegraded` for the comparison. Series are request-share skew, not utilisation skew: heterogeneous hardware can be correctly imbalanced by share. A two-node fleet is noisy; the settled guard and the numeric table are the mitigation.

### Saturation aggregates existing points

Active requests come from `Point.Active`; waiters/timeouts from the CPU plan; sessions busy/total from model points. Nodes that omit a field are excluded from that aggregate and counted in `nodes_reporting`, never coerced to zero. This makes fleet saturation implementable independently of the node-diagnostics change, though both read the same fields.

### Structured bindings, no duplicated prose

Expose `Kinds` counts with node ids and `First`/`Action`/`Phase`/`Share` from `FleetRecommendation`. Do not restate per-resource explanations; the advice sentence stays the human summary.

### Rows carry existing values, not new data

Fleet rows gain p95, CPU, cache hit, error rate, `reason` and the full health signal list, all already in `nodeSnapshot`/`Health` output. No new snapshot fields are needed for rows; the work is `app.js` and accessible labels.

## Risks / Trade-offs

- [Headroom in admission tokens diverges from throughput when batching or model mix changes] → label it CPU-budget headroom, not guaranteed reserve; keep throughput next to it.
- [Two-node or low-traffic skew noise] → settled guard; show counts; avoid color-only thresholds.
- [Heterogeneous nodes] → name the metric request-share skew and the busiest node; do not call imbalance a fault.
- [Frame size] → seven scalars per second for 300 points is negligible; history shrink remains.
- [Older nodes without a CPU plan] → excluded from headroom; `nodes_reporting` makes that visible.

## Migration Plan

- No schema or protocol change; export the helper, rebuild the sidekick, redeploy. Rollback is the previous binary.

## Open Questions

None.
