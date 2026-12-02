# Tasks

## 1. Fleet measurement

- [x] 1.1 Export the existing headroom calculation as `embtop.FleetCPUHeadroom` and call it from `RecommendFleet` and the sidekick instead of copying the threshold. Verify `go test ./internal/embtop/ ./cmd/emb-sidekick/` and that `RecommendFleet` output is unchanged.
- [x] 1.2 Extend `fleetPoint` and `record` with error rate, active requests, CPU headroom, admission waiters, sessions busy/total and imbalance ratio; extend `buildSnapshot` with aggregate/min-node/uniform headroom, saturation aggregates and settled skew. Verify a new `cmd/emb-sidekick` test asserts the fields for a three-node fixture with one constrained node and their absence for an unreported plan.

## 2. Fleet UI

- [x] 2.1 Add fleet error rate, active requests and connections to the overview, plus a headroom meter with the minimum node and reporting count, saturation facts, and skew and headroom history. Label headroom as CPU-budget headroom. Verify `node --check cmd/emb-sidekick/assets/app.js` and the browser check in 3.1.
- [x] 2.2 Add binding-resource counts and the first node's identity/action/phase/share beside the advice sentence, and distinguish unreachable/stale/orphaned membership. Verify quiet fleets show no bindings and orphaned-but-answering nodes are not counted as lost capacity.
- [x] 2.3 Enrich membership rows with p95, CPU, cache hit, error rate, reason and the full health signal list, keeping the drill-down and aria labels. Verify peer values are comparable without opening a node and an idle node still reads idle.

## 3. Verification

- [x] 3.1 Run a local two-node fleet with both nodes on a tight `cpu_budget`, then load only one; verify the browser shows uniform-low headroom with the minimum node, saturation when queueing, a skew ratio naming the busiest node, and no overflow at a narrow viewport.
- [x] 3.2 Verify a quiet fleet shows no binding entries, no first node and no misleading skew ratio before the settle guard.

## 4. Documentation

- [x] 4.1 Add the fleet headroom, saturation, skew and row fields to the `emb-sidekick` section of `docs/operations.md`, stating that headroom is CPU-budget headroom and skew is request-share skew. Verify the text matches the behavior observed in 3.1.

## Workflow follow-up

- Run `just sandbox-deploy` after merge so the live `cli.emb.is/sidekick/` instance serves the new embedded assets.
- Archive the change once review is satisfied.
