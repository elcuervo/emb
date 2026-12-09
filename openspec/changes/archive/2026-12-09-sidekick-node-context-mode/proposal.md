# Proposal

## Why

In a multi-node fleet, drilling from the fleet overview into a node changes the content but not the chrome: masthead, toolbar, surface, and section rhythm stay identical, and the node's full health signal list is not shown. An operator can lose track of whether they are reading the fleet or one member, and the cluster's health story is spread across prose instead of being visible at a glance.

## What Changes

- Add a node-mode treatment to the sidekick browser monitor, active only when the fleet has more than one node:
  - a sticky node panel whose orange `NODE VIEW` header carries `NODE n OF m` and a fleet return, with no page inset or tinted surface;
  - a breadcrumb with a back control (`Fleet overview / <node>`);
  - the panel also carries health, request share, p95, sample freshness, and the node's complete signal list.
- Add cluster health visuals to the fleet overview:
  - a health composition ribbon with healthy/degraded/critical/no-data counts and a reporting count;
  - one health tile per node with sparkline, p95, CPU, cache, errors, and sample age, opening the node;
  - a p95-by-node comparison chart against the fleet p95;
  - error-rate, in-flight, admission-waiter, and sessions-busy series from the already-collected fleet history;
  - a stacked request-share area capped to the busiest nodes plus an "other" remainder.
- Add node health visuals to the node view:
  - the full signal list, latency band (p50/p95/p99) with executed counterparts, node-versus-fleet comparison bars, CPU-budget and admission queue meters, cache occupancy against the restore limit, and error and session series.
- Keep single-node configurations unchanged: no breadcrumb, back control, or cluster framing when there is no fleet.
- Keep the existing colour grammar for health marks: paper, amber, orange and grey keep their meanings in the graph, table and badges. The node-mode header uses the signal orange, but only as a labelled `NODE VIEW` band carrying `NODE n OF m`, so the mode is never conveyed by colour alone and no health is implied.

## Capabilities

### New Capabilities

None.

### Modified Capabilities

- `emb-web-monitor`: the node view must identify its node context and expose the node's health signals; the fleet overview and node view must visualise cluster and node health from the existing snapshot.

## Impact

- Browser assets only: `cmd/emb-sidekick/assets/app.js` and `cmd/emb-sidekick/assets/app.css`.
- The 12-node synthetic demo (`/demo.html`) is the review surface for the cluster treatment; the live fleet receives the same code.
- `docs/operations.md` embeds a node screenshot that will need regeneration.
- No Go changes, no new snapshot fields, no API or dependency changes.
- No additional browser requests: every visual reads the snapshot already streamed.
