# Proposal

## Why

A green CI run can mean the model-dependent suites never ran: `ci.yml:292-299` counts skips and prints `::warning::`, but never fails. The race detector covers six packages (`ci.yml:338-341`) while `embtop`, `embstress`, `telemetry`, and the commands are never raced. `EMB_BENCH_BUDGETS` (latency parity, memory, throughput scaling) is set by no workflow, so those budgets cannot fail a pull request. On a clean checkout without `models/minilm`, `go test ./...` fails 19 tests in `internal/registry` with `stat ../../models/minilm/model.onnx: no such file` instead of skipping like the rest of the package (observed; the full suite passes once `just download-model` runs). About 18 server tests still use `go srv.ListenAndServe()` plus `time.Sleep`, despite the synchronous helper added to remove that race.

## What Changes

- Make skipped fixture/model suites fail (or require an explicit, reviewed allowlist) so a green run is distinguishable from a partially executed one.
- Run the race detector over every package, or document exactly which packages are excluded and why.
- Wire `EMB_BENCH_BUDGETS` into a required job (or a required reference tier) so a performance budget can fail a PR.
- Make fixture-dependent `internal/registry` tests skip with the standard `test model not present: ... (run: just download-model)` message, so `go test ./...` is green on a clean checkout; alternatively make `just test` provision the fixture.
- Replace `go ListenAndServe` + sleep readiness in server tests with the existing synchronous helper, and remove the `getFreeAddr` bind-close-rebind TOCTOU.
- Add a `just race` recipe matching CI.

## Capabilities

### New Capabilities

None.

### Modified Capabilities

- `coverage-gate`: a green CI run SHALL NOT contain skipped fixture suites unless explicitly allowed.
- `performance-validation`: the per-change budget tests SHALL be enforced by CI, not only by a manual `just` target.
- `runtime-quality-validation`: the regression suite SHALL be deterministic on a clean checkout and SHALL exercise the served path under `-race`.

## Impact

- `.github/workflows/ci.yml`
- `justfile` (`test`, new `race`)
- `internal/registry/*_test.go` (skip guards)
- `internal/server/*_test.go` (synchronous startup helper)
- `scripts/coverage.sh`, `docs/testing.md`
- No production behavior change.
