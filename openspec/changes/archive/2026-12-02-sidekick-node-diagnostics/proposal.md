# Proposal

## Why

`internal/embtop` already parses the CPU admission gate, host throttling and steal, cache occupancy and restore headroom, truncation counters, the cached-vs-run split, and per-run phase means. `emb-top` and the headless output surface many of them. `cmd/emb-sidekick` drops them in `snapshot.go`, so an operator sees an advice sentence quoting numbers the page never shows and cannot tell "slow inference" from "the gate is refusing me" or "the host is starving me".

## What Changes

- Add a latest-only node `diagnostics` object (not per history point) carrying: CPU gate waiters, timeouts and wait time, budget-enabled flag, peak tokens, allowance and source; throttle/steal microseconds; cache bytes, restore limit/headroom/skipped; truncation counters for texts, pairs and images plus the window delta; and the cached-vs-run split (`PathCounts`, cached share, uncached p50/p95/p99/count).
- Add per-model cache entries, current/max bytes, cached requests/misses, and per-run phase means; add event `texts` and `preprocess_us`.
- Render the diagnostics in the node, model and event views, reusing the existing fact-list and meter patterns; unreported fields stay unavailable, never zero.
- Change no collector, endpoint, snapshot frame limit, or `internal/embtop`/server behavior.

## Capabilities

### New Capabilities

None.

### Modified Capabilities

- `emb-web-monitor`: the node, model and event views gain measured saturation, host-pressure, cache-occupancy, truncation and cached-vs-run evidence.

## Impact

- `cmd/emb-sidekick/snapshot.go`: projection structs and `pointOf`/`modelPointOf`/`eventOf`; new latest-only diagnostics assembly.
- `cmd/emb-sidekick/assets/app.js` (and CSS if a meter is added) plus `cmd/emb-sidekick/*_test.go`.
- No changes to `internal/embtop`, `internal/server`, wire fields, or `cmd/emb-top`.
- All new values come from the existing `Point`, `ModelPoint`, `ModelStats` and `Event`; no new server counters.
