# Tasks

## 1. Node context mode

- [x] 1.1 Set `body.dataset.view` and `body.dataset.cluster` in `render()` and verify on the 12-node demo that the fleet and node views expose different attributes in the DOM
- [x] 1.2 Style the cluster node mode as a sticky orange `NODE VIEW` header panel, with no page inset or tinted surface; verify on the demo that the panel differs from the fleet and that no mode rule uses a health fill
- [x] 1.3 Render the cluster breadcrumb with a `Fleet overview` back control and `NODE n OF m`; verify clicking back returns to the fleet and that a single-node run shows no breadcrumb
- [x] 1.4 Add the node context strip (name, address, state, health, share, p95, freshness) with accessible text and verify its values against the node hero and title band
- [x] 1.5 Render the node's complete signal list in the node view; verify the demo's hot node shows its signal and a node with none says so instead of rendering an empty block
- [x] 1.6 Verify the single-node layout is unchanged by opening the monitor with one `-node` target and confirming no cluster framing or return control

## 2. Node health visuals

- [x] 2.1 Draw the p50/p95/p99 latency band with executed-request counterparts; verify cache-served and executed values are distinguishable and missing attribution reads unavailable
- [x] 2.2 Add node-versus-fleet comparison bars for share, p95, CPU and cache; verify each bar matches its node value and the fleet value shown elsewhere
- [x] 2.3 Add CPU-budget headroom, admission waiter/timeout and cache-occupancy-versus-restore-limit meters; verify an older node with missing diagnostics shows unavailable rather than zero
- [x] 2.4 Add error-rate and sessions-busy series from retained history; verify a missing sample leaves a gap rather than a zero line

## 3. Fleet cluster health

- [x] 3.1 Add the health composition ribbon with healthy, degraded, critical and no-data counts plus the reporting count; verify the counts equal the membership rows in the demo
- [x] 3.2 Add one health summary per node (health, decimated request sparkline, p95, CPU, cache, errors, sample age) that opens the node; verify it opens the same node as the membership row and that a node with fewer than two samples says history is unavailable
- [x] 3.3 Add the p95-by-node comparison against fleet p95; verify the ordering and that the fleet rule matches the fleet p95 metric

## 4. Fleet pressure and share history

- [x] 4.1 Draw error rate, in-flight requests, admission waiters and sessions busy/total from `fleet.history`; verify each chart appears only when the window carries values and renders gaps for missing points
- [x] 4.2 Add the bounded request-share history with the eight busiest nodes plus a labelled remainder; verify the remainder is present in the 12-node demo and no node is drawn twice
- [x] 4.3 Verify the 1m and 5m buttons scope every new fleet series to the selected window and that no chart reads values from outside it

## 5. Accessibility and bounded rendering

- [x] 5.1 Give every new visual an accessible name stating its counts and values; verify by reading the rendered accessible names and confirming health is never colour-only
- [x] 5.2 Verify under reduced motion that the context strip, health summaries and all charts are complete without animation
- [x] 5.3 Verify a narrow viewport (<=640px) wraps the context strip, health summaries and charts with no horizontal scrolling
- [x] 5.4 Verify the rendering bounds at the maximum fleet size using a scratch copy of the demo with 64 nodes: summary sparklines stay decimated, share history stays capped, and the overview remains usable; restore the scratch copy

## 6. Documentation and integration

- [x] 6.1 Update the sidekick section of `docs/operations.md` to describe the node context and cluster health visuals, and regenerate the node screenshot it embeds
- [x] 6.2 Run `nix develop --command bash -c 'go test ./cmd/emb-sidekick/ -count=1'` and `nix develop --command bash -c 'golangci-lint run ./cmd/emb-sidekick/'`; verify both pass
- [x] 6.3 Build with `nix develop --command bash -c 'just build'` and verify the demo end-to-end: fleet -> node health summary -> node view -> back to fleet
- [x] 6.4 Verify a two-node live sidekick follows the same drill-down and that the demo still makes no network request and labels every screen as simulated
- [x] 6.5 Verify the diff contains only `cmd/emb-sidekick/assets/`, `docs/operations.md` and this change's artifacts, with no new dependency or endpoint

## 7. Node mode emphasis

- [x] 7.1 Replace the light node chip with a sticky orange `NODE VIEW` header carrying `NODE n OF m`; verify on the 12-node demo at desktop and 390 px
- [x] 7.2 Add the persistent `← Fleet overview` control and put the node name in the tab title; verify both and the single-node fallback
- [x] 7.3 Neutralize the main focus outline and regenerate the node screenshot; verify the computed outline and the docs image

## Workflow follow-up

- Archive the change with `openspec-archive-change` after review.
