# Tasks

## 1. Establish matched workloads

- [x] 1.1 Add reproducible shuffled, staggered and aligned twin replays with uniform, serial, single-model and multi-text controls as specified in `design.md`. Verify per-client length distributions, equal sorted corpus digests across permutations, full RESP replies, zero cache hits and identical real token totals. Document and exercise the commands in `BENCHMARK.md`.
- [x] 1.2 Inside `nix develop`, run `just bench-host-check`, record model inputs and actual layouts and collect repeated unchanged-runtime A/A samples and the 128-token comparison before production edits. Verify per-cell noise bands, successful work and actual processed slots with separate shape diagnostics.

## 2. Bound avoidable padding

Candidate B keeps one command per admission unit and partitions incompatible
rows inside the closed window. Compare against original solo bytes, not the
unchanged server's mixed-length output.

- [x] 2.1 Capture per-request row count and maximum encoded length during existing tokenization in `internal/pipeline`. Verify serial and asynchronous paths agree on truncated, multi-text and masked inputs without extra tokenizer calls. Benchmark shape tracking with `-benchmem` to check it adds no per-row allocations.
- [x] 2.2 Apply the extra-slot and reduction-boundary tests at the common append boundary. Verify thresholds, short/long in either order, the seven-token burst, equal lengths and compatible padding. Separate incompatible rows inside multi-text commands. Assert actual run shapes and ordered output positions.
- [x] 2.3 Preserve count, real-token and timing limits in both tokenization modes. Verify zero-budget count-only behavior, `max_batch: 1`, a lone oversized command, strict overflow carry, disabled batching, failed determinism probes, idle flush and timer expiry. Update `docs/configuration.md` and check its examples against the observed runs.
- [x] 2.4 Reset shape state on every flush and preserve response and admission accounting. Gate cancellation before and during dispatch, a canceled-only window, tokenizer/run errors, shutdown with carried work and subsequent recovery. Assert one outcome per caller, no stale state and exact real-token/processed-slot totals under `go test -race ./internal/pipeline`.

## 3. Validate the policy end to end

- [x] 3.1 Run affected pipeline, registry and server tests under the race detector, targeted lint and vet, `just bench-plain-emb` and `just verify-emb-multi` inside `nix develop`. Verify CPU byte equality across batch compositions, request truncation, ordered partial failures, configured budget reporting and unchanged provider tolerance rules. Record unavailable provider checks as skips.
- [x] 3.2 Run the interleaved comparisons in `design.md` on equivalent builds. Report per-cell medians, ranges, paired changes, A/A noise, actual rows and padded slots, CPU, throughput, latency, RSS, allocations and errors in `BENCHMARK.md`. Require the primary improvements and guard limits before retaining the policy; do not substitute the fixed-cap result for candidate evidence.
