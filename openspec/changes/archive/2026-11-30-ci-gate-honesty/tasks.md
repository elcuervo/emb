# Tasks

## 1. Stop hiding skips

- [x] 1.1 Add a skip allowlist file with a reason per entry and make the CGo test job fail when the skip count exceeds it; verify a planted skip fails the job.
- [x] 1.2 Print the skipped test names and the fixture to install on failure, and verify the output names them.

## 2. Widen race coverage

- [x] 2.1 Extend the race step to the command, dashboard, stress, and telemetry packages (or document each exclusion), and verify `go test -race` covers them.
- [x] 2.2 Add a `just race` recipe matching CI, and verify it runs the same package list.

## 3. Enforce performance budgets

- [x] 3.1 Wire `EMB_BENCH_BUDGETS` into a required job (relative assertions per change, absolute on the reference tier), and verify a planted regression fails it.
- [x] 3.2 Document the tier split in `docs/performance-validation.md`, and verify the documented command matches the job.

## 4. Make a clean checkout green

- [x] 4.1 Add the standard fixture skip guard to the failing `internal/registry` tests, and verify `go test ./...` passes with `models/` absent.
- [x] 4.2 Replace `go ListenAndServe` plus `time.Sleep` with the synchronous helper in the server tests, and verify `go test -race ./internal/server/` passes repeatedly.
- [x] 4.3 Remove the `getFreeAddr` bind-close-rebind race by binding `:0` and reading the server's address, and verify the startup test.
- [x] 4.4 Update `docs/testing.md`, and verify its commands run as written.

## Workflow follow-up

- Archive the change after one full CI cycle with the new gates is green.
