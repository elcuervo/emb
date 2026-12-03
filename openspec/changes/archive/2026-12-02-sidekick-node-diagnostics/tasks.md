# Tasks

## 1. Snapshot projection

- [x] 1.1 Add a latest-only node `diagnostics` object and populate it from the sampler's `Point`: gate waiters/timeouts/wait, budget-enabled, peak tokens, allowance/source; throttle/steal; cache bytes and restore limit/headroom/skipped; dropped-input counts plus a floored window delta; and the path split with `PathCounts`/`UncachedLatency`. Verify `go test ./cmd/emb-sidekick/` plus a new test asserting the values for a fixture and their absence when unreported.
- [x] 1.2 Add latest-only model diagnostics (cache entries, current/max bytes, per-run dispatch/admission/run means) and event `texts`/`preprocess_us`, omitting means when `runs == 0`. Verify the same package tests cover present and absent cases.

## 2. Node and model UI

- [x] 2.1 Render the node diagnostics: a facts block for gate and host pressure (host rows only when nonzero), cache occupancy/restore/skips in the cache block, dropped-input counts with an inline warning when the window delta is positive, and executed-request percentiles with the cached share in the tail block. Verify `node --check cmd/emb-sidekick/assets/app.js` and the local browser check in 3.1.
- [x] 2.2 Render model per-run phase means and cache occupancy in the model detail, and event text count and preprocessing phase in the event body. Verify in the browser against a busy model and an attributed image event, or mark unavailable when the node omits them.

## 3. Verification

- [x] 3.1 Run one local `emb` node under load with a one-token `cpu_budget` and a small cache; send a command above `max_texts`. Verify the browser shows admission waiters/timeouts, executed-versus-server percentiles, cache occupancy and a dropped-input warning, shows host rows only when nonzero, and has no horizontal overflow at a narrow viewport.
- [x] 3.2 Point the sidekick at a quiet or older node and verify every unreported diagnostic reads unavailable, with no dropped-input or host-contention claim fabricated.

## 4. Documentation

- [x] 4.1 Add the node diagnostics to the `emb-sidekick` section of `docs/operations.md`: gate pressure, host throttling/steal, cache occupancy and restore headroom, the dropped-input warning, and executed-versus-cache latency. Verify the text matches the behavior observed in 3.1.

## Workflow follow-up

- Run `just sandbox-deploy` after merge so the live `cli.emb.is/sidekick/` instance serves the new embedded assets.
- Archive the change once review is satisfied.
