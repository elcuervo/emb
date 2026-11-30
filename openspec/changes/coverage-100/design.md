# Design

## Context

The gate already measures cross-package coverage and enforces per-package floors (see `coverage-floors.txt` and `scripts/coverage.sh`). The remaining work is not measurement but reachability: 986 production blocks are never executed, and two structural boundaries cannot be exercised by a single-process test run:

- `internal/onnx/runtime.go` selects shared-library candidates by `runtime.GOOS` (`darwin` and `linux` lists). Only one branch can run per host.
- `website/repl/main.go` is the only production `func main`; it parses flags, constructs the bridge, serves, and exits. `internal/server/server.go` calls `log.Fatalf` on a bad cache config.

The tiny ONNX graph added in `internal/registry/image_model_test.go` establishes the pattern for the image phase: a real graph path with no downloaded model.

## Goals / Non-Goals

Goal: every production statement executes under a test that asserts its observable contract; the gate enforces 100% with one documented exclusion (the process entrypoint).

Non-goals: raising coverage of `cmd/*`, `bench/*`, or the Ruby gem suites (outside the production measurement); changing any wire format, configuration key, or runtime behavior; adding an OS CI matrix; adding a live-model or network dependency.

## Decisions

### Decision: 100% is measured as block equality, not a rounded percentage

`report()` currently prints one decimal; `99.95%` would display as `100.0%` and pass a `100` floor. The gate SHALL compare covered and total statement counts per package (`cov[p] == tot[p]`) from the merged profile and print the uncovered blocks (`file:start,end`, statement count) for any package that fails.

- Why: the target is "no unexecuted block", and rounding is exactly how a false pass hides.
- Alternative: keep a decimal floor at 99.9 — rejected; it reintroduces the drift the change exists to remove.

### Decision: exclude only a dedicated `main_entry.go`, verified to contain only `main`

`website/repl` needs a `func main`. It moves to a new file, `website/repl/main_entry.go`, while `run`, `loadPresets`, and `countPresets` move to `main.go`. `scripts/coverage.sh` drops profile rows whose file path is listed in a checked-in exclusion list (`coverage-exclusions.txt`), and fails if an excluded file does not contain exactly one top-level function named `main` or if the list names any file outside the production tree.

- Why a file, not a function-name filter: the profile format carries no function names; a file that is structurally a process boundary is auditable with a `grep` for `^func `.
- Why not move `main` to `cmd/repl`: `website/repl` is built and deployed from that path (`justfile`, `website/repl/Dockerfile`, `fly.toml`); moving it buys the same exclusion at the cost of deployment churn.
- Why not cover `main` in-process: it parses global flags and blocks in `ListenAndServe`; a test that drives it is an integration test of the process, not of the behavior.

### Decision: process-terminal paths return errors from testable functions

- `internal/server`: extract the cache-config parse (already an error-returning helper) and make its failure return an error from a testable constructor path; `cmd/emb` keeps the `log.Fatalf`. Across the 82 existing `New` call sites, prefer the smallest seam that keeps the public call sites unchanged: a package-level `fatalf` function variable (the pattern already used for test seams in this repo) that a test replaces, asserting the message and that no server is returned. No behavior change.
- `website/repl`: `main` becomes `if err := run(os.Args[1:]); err != nil { log.Fatal(err) }`; `run` returns preset, sidekick, and serve errors. The serve path takes an injectable listen function so an `http.ErrServerClosed` and a real listen error are both reachable without a fixed port.

### Decision: platform selection becomes a pure helper

`internal/onnx` extracts the candidate lists and probe loop:

```
libraryCandidates(goos string, exeDir string) []string   // pure, table-tested for darwin/linux
initFirst(candidates []string, init func(string) error) error
```

`InitEnvironment` builds candidates for the running OS and calls `initFirst` with `ort.SetSharedLibraryPath` + `ort.InitializeEnvironment`. Tests drive both OS lists and the exe-directory fallback with a fake `init`, on any host.

- Why: 100% on one runner without merging profiles across an OS matrix.
- Alternative: a darwin+linux CI matrix with merged profiles — rejected: more CI surface, and `go tool covdata` is not wired to `-coverprofile`; merging text profiles adds tooling for a six-line helper.

### Decision: gate flips per package, then totals

Each package's floor moves to 100 in the same change as its last gap, so the gate never has to be disabled. `TOTAL_PROD` moves to 100 after the last package. `coverage-floors.txt` stays as the scope inventory (unknown production packages still fail), with its header updated to say the entries are 100 by policy.

- Why not delete the floors file: it names the production universe; without it a renamed or dropped package silently leaves the gate.

### Decision: tests assert contracts, not execution

Every added test names the behavior: the exact error (value or message), the state transition, the bytes written, or the decision taken. Table-driven cases and the existing seams (`newNamedSession`, fake sessions, `httptest`, temp dirs) are preferred. Branches that are defensive (e.g., `extract` shape mismatches) are driven directly with crafted inputs, which is already the style of `internal/registry/image_test.go`.

- Why: the archived `coverage-confidence` change exists because a percentage overstates confidence; executing a function to bump a number repeats that mistake.

## Risks / Trade-offs

- [White-box tests ossify refactors] → assert observable contracts; prefer exported APIs and existing seams; keep helper tests at the boundary they guard.
- [Suite wall-clock grows] → fake sessions, temp dirs, no sleeps; bench/budget and the suite wall-clock are acceptance gates.
- [A defensive branch is genuinely unreachable] → it is dead code: delete it rather than test it; the deadcode gate covers the other direction.
- [Coverage becomes a merge tax] → accepted: every new production block ships with a test. The gate names the block, so the fix is obvious.
- [Seams themselves are production code] → each seam is covered by the test that injects it; no uncovered seam is allowed.
- [Exclusion list drifts] → the gate fails on a stale entry or an excluded file that is not exactly one `main`.
- [Local DINOv3 fixtures missing sidecars] → record the baseline from a fixture-complete run (CI or `just download-dinov3-model`), never from this host's partial tree.

## Migration Plan

1. Land gate mechanics and the baseline report (no floor change).
2. Land the image phase; flip image floors to 100.
3. Land the boundary refactors (onnx helpers, server seam, repl `run`) with their tests.
4. Cover the remaining packages in size order; flip each floor to 100 with its last gap.
5. Flip `TOTAL_PROD` to 100 and run the acceptance checks (unit/race/full, `just lint`, `just deadcode`, `just bench-budgets`, system tests).
6. Rollback: revert the test additions and gate changes; no runtime state, data, or configuration is touched.

## Open Questions

None that change the specs or task breakdown. Whether `cmd/*` and `bench/*` later join the 100% bar is explicitly out of scope.
