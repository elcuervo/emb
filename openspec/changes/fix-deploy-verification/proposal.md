# Proposal

## Why

`just deploy-check` (and `just website-presets-live-check`) compares every `*.lua` under `website/repl/presets` — 14 files — with the digests the sandbox preloads — 10 — so it reports `stale: bridge is missing 4 preset(s)` on every run, and the operator is told to redeploy in response to a false positive. A malformed 200 response is also reported as stale although the docstring says malformed is exit 2, and the spec requires probing a "revision" neither the bridge nor the DNS service exposes.

## What Changes

- The expected digest set is derived from the sandbox's own config (`website/repl/sandbox.yaml` → `scripts:`), the same source the bridge loads, instead of globbing the directory.
- A malformed or unreachable response returns the documented exit 2; only a version or digest difference is stale (exit 1).
- `/api/status` is bounded like every other upstream call: it does not queue behind the single serialized connection and does not bypass the sandbox's rate/spend limits.
- The deployment-verification requirement names the surfaces actually probed (bridge status, DNS version) and drops the unimplemented revision claim.

## Capabilities

### New Capabilities

None.

### Modified Capabilities

- `site-deployment`: verification compares the deployed bridge and DNS against the repository, and a malformed reply is distinguished from a stale one.
- `sandbox-service`: the status probe is subject to the sandbox's spend bounds and cannot stall the exec surface.

## Impact

`scripts/deploy-check.py`, `justfile`, `docs/operations.md`, `website/repl/bridge.go`, `website/repl/bridge_test.go`.
