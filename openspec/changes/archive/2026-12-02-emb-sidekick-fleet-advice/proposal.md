# Proposal

## Why

`emb-sidekick` already computes the fleet sizing advice — `snapshot.buildSnapshot` calls `embtop.RecommendFleet` and puts the same sentence `emb-top` renders as its `SIZING` line into the snapshot's `fleet.advice` field. The browser never reads that field, so an operator watching a fleet in the sidekick sees health and load but not the one actionable note telling them what to change for better throughput.

## What Changes

- Render the fleet snapshot's existing `advice` string in the sidekick's fleet overview, using the same "Suggested check" treatment the node and model views already use.
- Change no collector, endpoint, snapshot field, or recommendation rule: the data and the `RecommendFleet`/`Advise` parity with `emb-top` are already correct.
- Render nothing when the recommendation is empty, so a quiet fleet does not get an empty advice block.

## Capabilities

### New Capabilities

None.

### Modified Capabilities

- `emb-web-monitor`: the fleet overview requirement gains an advisory sizing line — the fleet view must carry the same fleet-level advice `emb-top` derives, and must show none when there is nothing to advise.

## Impact

- `cmd/emb-sidekick/assets/app.js` (`fleetView`): one conditional render call in the fleet view.
- `cmd/emb-sidekick/assets/app.css`: no new rule expected; the existing `.advice` style is reused.
- No change to `cmd/emb-sidekick/snapshot.go`, `internal/embtop`, HTTP endpoints, or `emb-top` behavior.
- Verification: a Go check that the snapshot still carries the fleet advice, plus a browser check of the fleet overview against a local fleet; the live sandbox instance updates only after `just sandbox-deploy`.
