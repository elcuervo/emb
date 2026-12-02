# Tasks

## 1. Fleet advice rendering

- [x] 1.1 In `cmd/emb-sidekick/assets/app.js` `fleetView`, append `advice(fleet.advice)` after the fleet title band when the string is non-empty. Verify `go test ./cmd/emb-sidekick/` and `go build ./cmd/emb-sidekick` pass.
- [x] 1.2 Add a `cmd/emb-sidekick` test that builds a snapshot from a fixture node whose window binds and asserts `Fleet.Advice` is non-empty, plus a quiet fixture whose `Fleet.Advice` is empty. Verify `go test ./cmd/emb-sidekick/ -run 'Advice|Snapshot' -count=1` passes.
- [x] 1.3 Run a local fleet (`emb` nodes plus `emb-sidekick -nodes ...`) under `nix develop`, open the fleet overview, and verify the "Suggested check" line names the binding resource when a node binds, disappears for a quiet fleet, and wraps without overflow at a narrow viewport.

## 2. Documentation

- [x] 2.1 Add the fleet sizing advice to the `emb-sidekick` section of `docs/operations.md`: it shows the same advisory sentence as `emb-top`'s `SIZING` line and shows none when quiet. Verify the text matches the behavior observed in task 1.3.

## Workflow follow-up

- Run `just sandbox-deploy` after merge so the live `cli.emb.is/sidekick/` instance serves the new embedded assets.
- Archive the change once review is satisfied.
