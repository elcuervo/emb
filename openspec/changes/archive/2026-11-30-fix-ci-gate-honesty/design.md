# Design

## Context

See proposal.md — Why. `ci.yml` consumes `go test -json` through `jq -r 'select(.Action=="skip")'` and compares each `pkg<TAB>test` with `grep -qF "$pkg $test"`. `.github/skip-allowlist.txt` holds `<package> <test> # reason` lines, so the reason is present but never printed. `ci.yml:641-653` sets `EMB_BENCH_BUDGETS=1` only on `reference-arm64` (`if: workflow_dispatch`), which runs bench scripts rather than `go test`. `scripts/coverage.sh` drops `/cmd/` and `/bench/` blocks and rejects `cmd/*|bench/*` entries in `coverage-exclusions.txt`. `internal/config/docs_test.go` asserts a key's backticked form or `key:` appears anywhere in `docs/configuration.md`.

## Goals / Non-Goals

**Goals:**
- One matcher, testable on its own, that fails on any skip not named exactly.
- Every allowlisted skip visible with its reason.
- Specs that state the enforced tiering and the real exclusion lists.

**Non-Goals:**
- Making absolute budgets run per pull request; the project's own design places them on a qualified reference host.
- Changing the coverage percentage or the excluded packages; only the description of them.

## Decisions

- **Extract the matcher into `scripts/check-skips.sh`.** It takes the `go test -json` stream and the allowlist, compares `$1 == pkg && $2 == test` with `awk`, prints `allowlisted: <line>` or `unexpected skip: <pkg> <test>` and exits non-zero on any unexpected skip. CI calls it, and the task verification calls the same file with planted fixtures — no second implementation to drift.
- **Keep the allowlist format.** The `# reason` suffix already separates rule from explanation; printing the matched line carries the reason with no parser.
- **State the tiers in the spec.** The smoke gate is the required per-change check; absolute budgets are recorded on the reference tier. This matches `ci.yml`, `.github/skip-allowlist.txt`'s comments, and the archived `ci-gate-honesty` design's non-goal ("running the full reference tier on every pull request").
- **Check the docs table, both directions.** Parse the `| key | ... |` rows of the reference table in `docs/configuration.md`, compare against the parser's yaml tags, and compare back. A key mentioned in prose no longer satisfies the check. The parser's key set is already available from `configYAMLKeys`.

## Risks / Trade-offs

- Tightening the allowlist match will fail the gate for a skip that previously passed as a prefix → that is the intent; task 1.3 runs the current tree through the new matcher before merging.
- A package-level skip now needs an explicit empty-test entry → an entry no skip produces is also detectable later; not enforced here because the allowlist is reviewed by hand.
- Parsing markdown tables is brittle to a docs re-layout → the check fails loudly and the table is a fixed reference surface, not prose.

## Migration Plan

Land the matcher, remove any allowlist entry the current tree no longer produces, then merge. No runtime change.
