# Tasks

## 1. Correct the external workloads

- [x] 1.1 Extend `bench/fargate/load.rb` for pipelined corpus replay and same-text twins with complete RESP validation. Exercise it against a local recording RESP fixture: verify distinct inputs across clients, matching twin bytes, final partial pipelines, ordered replies, and rejection of null, wrong-length, truncated and error replies.
- [x] 1.2 Route `bench/fargate/main.go` unique-text cells through the deterministic corpus mode with caching disabled. Check command and latency counts, preserve existing fixed, mixed and warm controls, and verify with a small matrix including count 17, three clients and pipeline depths 1 and 8.
- [x] 1.3 Version unique-text methodology in bundles and enforce it in diffs. Extend `bench/fargate/main_test.go` to reject missing or different methods on the same host, retain legacy host refusals and accept matching controls with existing tolerance checks. Run `go test ./bench/fargate` inside `nix develop`.
- [x] 1.4 Correct `bench/tune-execution.sh` to drive cold, prewarmed and cache-disabled control twins, check both model counters, and propagate failures. Exercise the recipe against two ready models and verify an occupied port, failed driver and unexpected cache service produce no successful cell or leaked server.
- [x] 1.5 Update `BENCHMARK.md` reproduction steps and `docs/performance-validation.md` comparison rules. Verify commands against the corrected driver and mark the historical twin speedup and execution matrix as unverified for cold inference; require fresh unique-text baselines.

## 2. Make local inference metrics trustworthy

- [x] 2.1 Add real twin `EMB.MULTI` to `BenchmarkInferencePairs` alongside the three existing controls, using the same seeded length mix, disjoint cold identifiers and an explicit in-flight limit. Test the observed command shape and that warmup precedes all measurement boundaries, including on repeated passes.
- [x] 2.2 Validate complete replies and account for failures and drops. Test failed legs, wrong arity, null slots, RESP errors, incomplete frames, wrong dimensions and transport errors; verify no failed pair counts as completed and offered equals completed plus dropped plus errored.
- [x] 2.3 Derive successful single-text rows, hits and runs from isolated per-model deltas after drain. Test coalesced rows, mixed cache service, repeated miss probes, all-hit and incomplete-attribution passes. Verify unavailable CPU/row is nonnumeric in JSON and not emitted as a numeric Go metric.
- [x] 2.4 Document the local report, CPU/memory scope, concurrency controls and validity rules in `BENCHMARK.md`. Run `just bench-inference` inside `nix develop` with MiniLM and BGE, inspect every dispatch/cache case and verify warm zero-run and cold zero-hit results. Report missing fixtures or skipped cells explicitly.

## 3. Establish the baseline before production edits

- [x] 3.1 Run `just bench-host-check` and record qualification, revision, model/tokenizer digests, selected layouts, cache and batch settings, corpus, driver and offered load. Verify all comparison arms use the same corrected tooling and unchanged production code for the A/A control.
- [x] 3.2 Capture repeated A/A samples at 1/4/8/16 clients for cold and warm twins, mixed lengths and single-model controls. Include fixed-rate and saturation runs, check completed work and errors, and record per-cell spread and noise bands as defined in `design.md`. Do not infer capacity from an unsaturated fixed rate.
- [x] 3.3 Collect CPU and allocation profiles separately from timing, correlate with `MONITOR`, `EMB.INFO` and `EMB.STATS`, and isolate native timing when CGo hides the split. Produce a ranked cost breakdown with sample coverage, client overhead and unattributed time; name the primary metric and guard cells before selecting a patch.

## 4. Optimize the measured bottleneck

- [x] 4.1 Add a focused benchmark reproducing the top actionable cost on the unmodified runtime. Verify it exercises the profile's input distribution and control case, such as alternating versus stable tensor shapes or short versus long cached and missed keys, and record `-benchmem` results before editing the path.
- [x] 4.2 Make one isolated change to the measured server, pipeline or ONNX path. Include targeted regression cases for the affected invariants in `design.md` and run the changed package and caller tests, including the race detector for shared state. Verify the benchmark and profile show the intended cost reduction, not work moved into another phase.
- [x] 4.3 Compare each candidate independently against the corrected baseline using the interleaved A/B rule in `design.md`. Reject noise-only gains, extra failures or drops, output changes, and material tail or memory regressions. Re-profile before considering another change and repeat the focused benchmark and checks for each retained path.
- [x] 4.4 Report the before/after medians, ranges, paired deltas and counts for throughput, p50/p95/p99, CPU per completion and inferred row where available, allocations and RSS. Include commands, host status, profile attribution, correctness, rejected changes and limits. Verify each claimed gain exceeds its A/A band; label local findings exploratory and publish reference figures only for qualified matching hosts.

## 5. Verify the integrated result

- [x] 5.1 Inside `nix develop`, run the affected benchmark and caller tests, targeted lint/vet, `just bench-plain-emb` and `just verify-emb-multi`. Verify pinned embeddings, byte equality to sequential calls, admission behavior, restored-cache hits, ordered partial failures, truncation, RESP2/RESP3 and BLOB/VALUES. Record skips separately from passes.
- [x] 5.2 Recheck the combined retained changes against unchanged production code with identical workloads and the existing same-host gates where qualified. Verify the final report matches the measured build, discloses unavailable evidence and contains no production claim from an unqualified host.
