# Design

## Context

See proposal.md — Why. `scripts/deploy-check.py` builds `local_presets()` from `PRESETS.glob("*.lua")`; the bridge builds its `/api/presets` list from the scripts each configured model preloads (`website/repl/main.go`), and the deployed config is `website/repl/sandbox.yaml`. On this tree that is 14 files against 10 preloaded ones. `Bridge.handleStatus` calls `serverVersion` → `roundTrip`, which takes `b.mu` and a command deadline of `b.limits.Timeout` (30 s), unlike every admitted path (`chargeShape`/`rate`/`charge`/`acquireSlot`) and unlike the readiness probe, which uses `TryLock` with a 2 s deadline.

## Goals / Non-Goals

**Goals:**
- One source of truth for the expected preset digests.
- Exit codes that mean what the header says.
- A public probe that cannot starve the exec surface or hold the connection for a command deadline.

**Non-Goals:**
- Probing the static site from the deployment check; the version stamps are checked by `website-version-check` against the tree, and the deployed tree is same-artifact.
- Adding a revision field to the bridge or DNS service.

## Decisions

- **Read the expected set from `sandbox.yaml`.** Reuse the loader shape `website/tools/stamp-presets.py` already uses (`SANDBOX_CONFIG` → per-model `scripts:`), so the check compares the repository's config with the deployed config rather than with the directory. Alternative: compare only `live - local` (accept extra files) — hides a preset that was added to the config but not deployed.
- **Malformed is exit 2.** A non-JSON 200, a missing `presets` key, or a DNS body that is not a version is "the endpoint is not the service", which is the unreachable class, not a stale deployment. Useful distinction because `just deploy-check`'s advice for exit 1 is "redeploy".
- **Bound the status probe: rate-charge it, then try the connection without blocking.** Charge through the existing limiter, then use a `TryLock` variant of the round trip with a short deadline and answer "busy" when the connection is in use. Alternative: cache the version for N seconds — one more TTL to reason about, and a cached version hides a just-finished deploy; the busy answer is honest and cheap.
- **Name the probed surfaces in the spec instead of a revision.** The service does not expose a revision; adding one is a deploy-pipeline change with no consumer. The spec lists bridge version + digests and DNS version.

## Risks / Trade-offs

- Parsing `sandbox.yaml` in Python duplicates a small config shape → the check fails loudly if the shape changes, and `stamp-presets.py` already parses the same file, so a second consumer is not a new convention.
- A status probe during a busy upstream answers "busy" instead of a version → correct under load; an idle deployment (the verification case) always gets a version.
- `TryLock` means the probe can miss a version that a concurrent visitor command is fetching → the check retries once after a short sleep, keeping the verification deterministic.

## Migration Plan

No deployment change. Deploy and re-run `just deploy-check`; it should exit 0 on a current deployment and 1 on a stale one.
