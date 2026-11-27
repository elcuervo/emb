# Design

## Context

See `proposal.md` — Why. Constraints: the suite is stdlib-only (no testify), `readRESPComplete`, `waitFor`, and `waitBudgetQueue` already exist in-package, and `batcher_budget_test.go` is required to stay gate-based.

## Goals / Non-Goals

**Goals:** every changed test fails when the behavior it names is wrong, and no test depends on wall-clock ordering.

**Non-Goals:** coverage targets, new test frameworks, or testing untested CLIs.

## Decisions

**Reuse the existing helpers instead of adding new ones.** `readRESP` delegates to `readRESPComplete`; readiness uses the existing bounded dial retry; permit tests use `waitBudgetQueue`. Adding a second helper per concern would be the same code with a new name.

**Gate on observable state, not longer sleeps.** Where the assertion needs "the second call is queued", the test waits for the queue/waiter to appear (white-box, same package) rather than sleeping longer.

**Delete the wall-clock subtest.** The gated "serial path cannot overlap" subtest already proves the property; a second 60 ms-bounded copy only adds a flake source.

## Risks / Trade-offs

- [White-box queue observation couples tests to internals] → these tests already live in-package and the batcher contract file requires this style.
- [Removing the sleep-based readiness test could hide a slow bind] → the retry is bounded, so a real bind failure still fails, just with the serve error instead of a dial error.

## Migration Plan

None; test-only.
