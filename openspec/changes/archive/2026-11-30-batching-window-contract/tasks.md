# Tasks

## 1. Implement the window

- [x] 1.1 Add a post-dispatch accumulation timer to the batcher that flushes when the window elapses or a batch bound is reached; verify with a gated-fake test that two requests arriving during a run share the next batch.
- [x] 1.2 Preserve idle-flush so a lone request on an idle loop is served without waiting; verify the existing lone-request test still passes.
- [x] 1.3 Reuse one `time.Timer` with stop-drain-reset, and verify no per-batch timer allocation in the benchmark.

## 2. Keep the bounds and reporting truthful

- [x] 2.1 Verify `max_batch` and `max_batch_tokens` still bound every dispatch, including window flushes.
- [x] 2.2 Report the effective window from the field the loop uses in `EMB.INFO`/`EMB.STATS`, and verify a degraded model reports `0` and a configured model reports its value.
- [x] 2.3 Update `embtop` advice to describe the real window, and verify its unit test.

## 3. Document and gate

- [x] 3.1 Correct `docs/configuration.md` and `BENCHMARK.md` to match the implemented timer, and verify the stated default matches the config default.
- [x] 3.2 Run `EMB_BENCH_SMOKE=1 go test ./internal/server/` and verify the smoke assertions still pass with the window enabled.

## Workflow follow-up

- Archive the change after the smoke gate and the batcher tests pass together.
