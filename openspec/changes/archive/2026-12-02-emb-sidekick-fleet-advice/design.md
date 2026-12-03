# Design

## Context

See `proposal.md` for motivation. Relevant current state:

- `cmd/emb-sidekick/snapshot.go` builds `fleet.Advice` from `embtop.RecommendFleet` over `embtop.SamplerFleetRecInput` for every reachable node, and sends it in every snapshot frame.
- `cmd/emb-sidekick/assets/app.js` renders `node.advice` and `model.advice` through one `advice(text)` helper ("Suggested check") but never reads `fleet.advice`.
- `cmd/emb-top/fleet.go` renders the same recommendation as its `SIZING` line, built from the same helper and the same reachable-node filter.
- Assets are embedded with `//go:embed assets/*` (`cmd/emb-sidekick/main.go`), so any browser change ships in the binary.

## Goals / Non-Goals

**Goals:**
- Make the fleet sizing advice visible on the fleet overview with the same content `emb-top` states for the same nodes.
- Keep the change to the browser surface.

**Non-Goals:**
- Changing `RecommendFleet`, `Advise`, the snapshot schema, or the sampling cadence.
- Reworking where node/model advice appears (it already renders today).
- Adding alarms, history, or persistence for advice.

## Decisions

### Render the existing snapshot field; do not add a field or endpoint

`fleet.advice` already contains the exact text `emb-top` shows. Alternatives considered:

- **New structured advice object** (`action`, `phase`, `share`) — rejected: no consumer would render more than `text`; it would expand the wire contract without behavior.
- **Server-side HTML fragment** — rejected: breaks the snapshot's data-only design and would need escaping rules the JS avoids.

The render is one conditional in `fleetView`:

```js
if (fleet.advice) content.append(advice(fleet.advice));
```

### Placement: top-level line after the fleet title band

The advice is a sentence about what to change, not a metric, so it does not belong in the title band's label/value facts. Placing it after `titleBand(...)` and before the history section keeps it above the fold on both wide and narrow viewports. It reuses the existing `.advice` rule.

### Empty advice renders nothing

`RecommendFleet` returns an empty recommendation for a quiet fleet (and for zero nodes). The `if (fleet.advice)` guard is the whole quiet-fleet behavior; no placeholder.

### Parity relies on the shared builder, not a copied filter

Both futures call `embtop.SamplerFleetRecInput` over reachable nodes. The sidekick builds its `recs` in the same loop that computes health, filtering `state == connected || idle`. No parallel rule is introduced.

## Risks / Trade-offs

- [Long advice sentence includes a first-node name and could overflow a narrow column] → reuse `.advice`, which already wraps node/model advice; verify in a narrow viewport during browser check.
- [Advice text parity could drift if either side changes its reachable-node filter] → both sides call the shared `SamplerFleetRecInput`; a Go test asserts the snapshot's fleet advice equals `RecommendFleet` on a fixture.
- [A stale snapshot from an older server omits `advice`] → the field decodes as `""`, so nothing renders; no client-version logic.
- [Sandbox instance lags the source] → assets are embedded; the deployed sidekick updates only on `just sandbox-deploy`.

## Migration Plan

- No schema, protocol, or state migration.
- Rebuild `emb-sidekick` (assets are embedded); the old binary keeps working unchanged.
- Rollback is redeploying the previous sidekick binary; no data to undo.

## Open Questions

None.
