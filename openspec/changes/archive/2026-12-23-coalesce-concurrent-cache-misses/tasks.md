# Tasks

## 1. Establish the collision baseline

- [x] 1.1 Add a repeatable cache-collision workload using the existing validated RESP driver and the corpus orders in `design.md`. Test command counts, namespace isolation, per-key multiplicity, per-model entry deltas and complete replies, including a warm replay with zero pool work.
- [x] 1.2 Document reproduction in `BENCHMARK.md`. Inside `nix develop` run `just bench-host-check` and collect the unchanged-runtime A/A matrix, including disjoint, warm and disabled-cache controls. Verify model digests, layout, no evictions, row attribution and noise bands before runtime edits.

## 2. Coordinate eligible text misses

- [x] 2.1 Implement bounded outstanding-key registration, publication and retirement in `internal/server`. Use gated race tests to verify one owner, separate model generations, concurrent distinct-key progress, the miss-to-claim race, capacity bypass and complete cleanup after success, rejection and failure.
- [x] 2.2 Integrate `embedTexts`, `processMultiPair` and scripted `emb.embed` without coordinating cache hits or disabled caches. Verify cross-path sharing, partial hits, repeated positions, reversed overlapping miss sets, grouped owner submission, probe-failed/untested multi-row bypass, truncation, restored entries and both reply formats.
- [x] 2.3 Preserve caller-specific admission and error semantics. Gate and test follower expiry, owner expiry before admission, already admitted work, queue-full, sibling failure isolation, independent retry, ordered null slots and shutdown with blocked followers. Verify no leaked waiter, permit or entry under `go test -race ./internal/server`.
- [x] 2.4 Verify cache publication under concurrent model/global flush, eviction, oversize rejection, resize and snapshot capture. Assert one owned insertion, no waiter reinsertion, immutable output and unchanged LRU accounting. Document the in-flight and flush behavior in `docs/operations.md` against those scenarios.

## 3. Measure actual work and decide

- [x] 3.1 Attribute joined responses separately from cache hits, owner execution and pool rows in isolated measurements. Exercise real and scripted consumers, validating logical request counts, per-model reconciliation and rejection of missing attribution without changing the public RESP shapes. Update `BENCHMARK.md` with the accounting rules.
- [x] 3.2 Run the corrected interleaved comparisons and cache microbenchmarks in `nix develop`. Report paired rows, CPU, latency, throughput, allocation and RSS results with sample counts in `BENCHMARK.md`. Apply the design's acceptance criteria and existing cache cost gates; reject regressions or inconclusive gains rather than claiming a win.
- [x] 3.3 Run targeted server and script race tests, lint and vet, `just bench-plain-emb` and `just verify-emb-multi`. Verify pinned bytes, partial errors, RESP2/3 and BLOB/VALUES parity, recording missing fixtures or skipped checks separately.
