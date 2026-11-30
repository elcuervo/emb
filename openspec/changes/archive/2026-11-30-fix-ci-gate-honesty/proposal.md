# Proposal

## Why

Three of the gates this change set adds do not enforce what they say. The skip allowlist is matched with `grep -F "pkg test"`, so a skip whose name prefixes an allowlisted one (a new `TestLayaInt8` next to `TestLayaInt8Parity`) and every package-level skip (`$test` empty) pass silently, and the allowlist's reasons never reach the log. The performance spec requires a "required CI check" for the absolute budgets, but `EMB_BENCH_BUDGETS` is set only on the manual reference tier, so no pull request is gated by them. The coverage floor claims the entrypoint `main` is the only exclusion while the gate drops all of `cmd/*` and `bench/*`.

## What Changes

- The skip gate matches the two fields exactly, echoes the matched allowlist line (with its reason), and names the failing test and available fixture when nothing matches. The matcher moves to a script so the same code runs in CI and in its own verification.
- The performance requirement states the actual tiering: the relative smoke gate is the required per-change check; absolute latency, memory, and throughput-scaling budgets run on the reference tier and never gate a pull request.
- The coverage requirement names the exclusions the gate implements — `main` entrypoints, the `cmd/` command packages, and the `bench/` harnesses — consistently with its own "Exclusions are documented" requirement.
- The docs requirement matches the check that exists: the reference table lists every accepted key, and a key documented only in prose or rejected by the parser fails the check.

## Capabilities

### New Capabilities

None.

### Modified Capabilities

- `coverage-gate`: the floor's exclusions and the skip-gate matching rules are stated as implemented.
- `performance-validation`: per-change required gate versus reference-tier absolute budgets.
- `product-docs`: the docs check verifies the reference table, in both directions.

## Impact

`.github/workflows/ci.yml`, `.github/skip-allowlist.txt`, `scripts/check-skips.sh` (new), `openspec` specs, `internal/config/docs_test.go`, `docs/performance-validation.md`.
