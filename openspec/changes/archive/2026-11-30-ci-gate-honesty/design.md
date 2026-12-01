# Design

## Context

See `proposal.md` — Why. CI counts skips but only warns, the race detector covers six packages, `EMB_BENCH_BUDGETS` is set by no workflow, `internal/registry` hard-fails without the minilm fixture, and about 18 server tests still use `go ListenAndServe` plus `time.Sleep`.

## Goals / Non-Goals

**Goals:**
- A green run means the fixture suites executed.
- Race coverage spans the served and command paths.
- A performance budget can fail a pull request.
- `go test ./...` is green on a clean checkout.

**Non-Goals:**
- Making absolute performance numbers gate on shared runners.
- Running the full reference tier on every pull request.

## Decisions

- **Skip allowlist file.** CI fails when the skip count exceeds the allowlist; the allowlist names the test and the reason. Alternative: fail on any skip — rejected, platform-conditional skips are legitimate.
- **Add a `race` job over the remaining packages** with a wall-clock budget, or extend the existing race step; document any exclusion with its reason.
- **Wire the budget tests into a required job.** Use the relative smoke gate for per-change gating and keep absolute budgets on the reference tier, so a shared runner cannot fail on noise.
- **Fixture guards in `internal/registry`.** Reuse the package's existing `test model not present: ... (run: just download-model)` skip helper; do not provision fixtures from `go test`.
- **Synchronous server startup.** Replace `go ListenAndServe` + sleep with the existing helper, and bind `:0` so the server reports its own address instead of `getFreeAddr`'s bind-close-rebind race.
- **`just race`** mirrors the CI command so a contributor can run it locally.

## Risks / Trade-offs

- Race coverage over all packages is slow → run it in the CGo job that already has the runtime, with a budget and a path filter.
- A skip allowlist can rot → require a reason and review it when the fixture changes.
- Budget tests are host-sensitive → relative assertions per change, absolute only on a qualified host.

## Migration Plan

No production change. Land the skip guards first (makes clean checkouts green), then the CI gates; a failing gate is fixed by installing the fixture or adding a reviewed allowlist entry.
