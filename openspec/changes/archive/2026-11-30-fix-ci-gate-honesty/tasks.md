# Tasks

## 1. Skip gate

- [x] 1.1 Add `scripts/check-skips.sh` that reads the test JSON and the allowlist, matches `pkg` and `test` as whole fields with `awk`, echoes each matched allowlist line, and exits non-zero on an unexpected skip; verify with a fixture whose skip name prefixes an allowlisted one (must fail) and a package-level skip (must fail without an empty-test entry).
- [x] 1.2 Replace the inline matcher in `ci.yml` with a call to that script; verify the job's output shows `allowlisted: … # reason` for each expected skip.
- [x] 1.3 Run the new matcher over the current tree's skip set and reconcile `.github/skip-allowlist.txt` (add the empty-test entry if any package-level skip exists); verify it exits 0 on the reconciled tree.

## 2. Performance tiering

- [x] 2.1 Rewrite "Per-change budgets are enforced by CI" to the two-tier contract and check `docs/performance-validation.md`'s "Which gate runs where" says the same; verify by reading the spec against `ci.yml:301` and `ci.yml:641-653`.

## 3. Coverage exclusions

- [x] 3.1 Rewrite "Coverage floor for production packages" to name the `cmd/` and `bench/` exclusions and add the "Exclusions match the gate" scenario; verify `scripts/coverage.sh`'s skip list and `coverage-floors.txt` agree with the text.

## 4. Docs check

- [x] 4.1 Parse the reference table rows in `internal/config/docs_test.go` and fail on a key absent from the table even when present in prose; verify by moving one key out of the table.
- [x] 4.2 Add the reverse check: every backticked key in the table is a parser yaml tag; verify by adding a fabricated row and observing the failure.
