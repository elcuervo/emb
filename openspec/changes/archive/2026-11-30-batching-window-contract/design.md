# Design

## Context

See `proposal.md` — Why. The batcher's run loop selects only on request/work/done channels. `timeout` is stored and reported but never used as a timer, so any positive value only selects the batcher over the worker pool.

## Goals / Non-Goals

**Goals:**
- The configured window actually coalesces requests that arrive while a batch is executing.
- An idle lone request is still served immediately.
- `EMB.INFO`/`EMB.STATS` and `embtop` report the effective window.

**Non-Goals:**
- Changing the default window, token budget, or determinism gating.
- Changing the `timeout: 0` worker-pool path.

## Decisions

- **Timer after dispatch, not before.** Once a batch is running, accumulate arrivals until the window elapses or a batch bound is reached, then dispatch. Starting the timer before the first dispatch would delay an idle request and contradict the idle-flush requirement.
- **Idle flush stays.** With no batch in flight, dispatch immediately with whatever is queued; the timer applies only to the accumulation that follows a dispatch.
- **Reuse one `time.Timer`**, stopping and draining it on each dispatch, so the window costs no per-batch allocation.
- **Report the effective value** from the same field the loop uses, so a degraded (determinism-failed) model reports `0` and a configured model reports its window.
- **Deterministic tests.** Drive the queue and assert run boundaries with gated fakes and white-box queue observation; no `time.Sleep` assertions.

## Risks / Trade-offs

- A window that is too large adds latency to requests that arrive just after a dispatch → cap it at the configured value and keep the idle-flush.
- Timer reset races can drop a tick → use the standard stop-drain-reset sequence and test it.
- Existing operators may have set `timeout` expecting a boolean; the change makes their configuration behave as documented, which is the intended fix.

## Migration Plan

No config migration. A deployment that relied on `timeout` as a boolean now gets the documented window; if that is undesirable, set `timeout: 0`.
