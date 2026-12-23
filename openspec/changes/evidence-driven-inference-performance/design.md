# Design

## Context

See `proposal.md` for the motivation. `BENCHMARK.md` identifies same-text twins as the production shape. Its separate four-model fleet capture rose from 53.1 to 53.9 req/s while p95 went from 280.1 to 490.3 ms at four versus eight workers per endpoint. This is a reason to investigate saturation, not a current twin baseline. There is no checked-in CPU profile for that workload. The legacy Fargate JSON files lack host fingerprints.

`internal/server/server.go` dispatches pairs independently under a shared deadline. `MONITOR` records individual legs, not client-visible command latency. Batched dispatch measures enqueue blocking; time in the queue, tokenization and the collection window can fall outside the reported phases. The unbatched worker includes tokenization in run time. Both paths include more than the native call. Summing overlapping legs or treating `run_us` as pure ONNX time would misidentify the bottleneck.

## Goals / Non-Goals

**Goals:** Isolate a material cost on the actual command, quantify its share, and reduce it without changing embeddings, response semantics, resource bounds or scheduling policy. Make an unsuccessful experiment distinguishable from a valid speedup.

**Non-Goals:** New serving APIs, production profiling listeners, a replacement benchmark CLI, global concurrency changes, model or precision changes, new cache semantics, and image, script or GPU tuning. No target speedup is assumed.

## Decisions

### 1. Generate each input once, before timing

Keep `redis-benchmark` as the primary fixed-input RESP driver. The current `bench/tune-execution.sh` and `bench/fargate/main.go` omit `-r`. Adding it alone samples with replacement and does not guarantee two placeholders expand identically. For exact-input cases extend the existing `bench/fargate/load.rb` corpus path, not the removed `emb-bench` tool. Generate a deterministic sequence with a unique fixed-width identifier per request and disjoint warmup and measurement ranges. Partition by absolute index across clients; bound pipeline writes to remaining commands, read every complete reply in order and time from submission through reply. Use the existing mixed-length path as a control without changing its corpus. Retain the Fargate client, pipeline, tier and repetition matrix; record the new method/version and reject old or mismatched unique-text cells before interpreting deltas. Never compare latency across different drivers as if only the server changed.

For the execution sweep, supply the same payload twice in one frame, validate two non-null bulk replies against each configured dimension and check cache and run deltas per model. Fail visibly on an occupied port, failed start, unready model, driver error or invalid cell; clean up only the owned server. Keep cache-disabled fixed twins separately labelled. Do not equate a substituted second model with the operator's export.

### 2. Measure successful rows, not lookups or calls

Extend `BenchmarkInferencePairs` rather than creating a second local harness. Preserve its fixed-rate open-loop schedule and single, serial and parallel controls; add one real twin command. Compare the same seeded short, typical and long texts in each mode. Make the in-flight bound explicit for 1/4/8/16 comparisons; it is a ceiling, not achieved concurrency. Use a separate sustained saturation sweep for capacity, since an offered 10 pairs/s cannot reveal capacity above that rate. Require model readiness, exercise every model and populate the entire warm corpus before starting timers, CPU samples or counters. Use fresh cold identifiers on repeated passes and avoid cross-arm cache state. Prepare frames outside timing; validate RESP types, arity, lengths and complete reads rather than just draining values. Never reuse a desynchronized connection.

In an isolated server with exactly one text per leg, take per-model pool request and run deltas around a drained, error-free pass. Each successful miss reaches the pool once; a batch counts several requests but one run. Reconcile inferred rows plus cache hits against successful legs. `processMultiPair` probes again after snapshot admission, so cache misses count lookups, not rows. Keep raw counters separate. For failed or inconsistent passes retain diagnostics, invalidate the comparison and mark uncertain attribution unavailable. A verified all-hit pass has zero rows and no CPU-per-row denominator. Account for every offer as completed, dropped or errored; use successful completions for throughput. Record per-command latency independently of per-model phases. Label in-process CPU, RSS and allocations as including the client; use separate-process server deltas to substantiate server savings.

### 3. Establish attribution before choosing a patch

Use the corrected harness on unchanged production code for both baseline and same-build A/A noise measurements. Pin model and tokenizer digests, corpus, cache size, batching configuration, CPU allowance, effective layout, driver, offered load and host. Use MiniLM and BGE for reproducibility and label them as proxies when SigLIP2 and the production second export are unavailable. The miniature in `testdata/plain-emb` validates behavior, not production capacity. Record `just bench-host-check` before measurement; follow `docs/performance-validation.md` for reference evidence. Do not treat missing models or a skipped benchmark as a pass.

Sample `EMB.INFO`, `EMB.STATS` and bounded `MONITOR` events separately from timing runs. Check event coverage, padding efficiency, dispatch, admission, runs, throttling and per-leg cache service. Collect CPU and allocation profiles in isolated Go benchmark runs; use block/mutex profiles only if waits warrant them. Distinguish client and server stacks and exclude setup. If CGo obscures attribution, time tokenization, padding, the admitted native call and pooling in diagnostic benchmarks; do not assign all CGo samples or unmeasured wall time to ONNX. Rank costs by contribution at the measured workload, not standalone microbenchmark speed.

### 4. Keep only a demonstrated improvement

Select the highest-impact actionable cost. These are alternatives, not a checklist of changes:

- For shape-related allocation pressure, contrast the fixed-shape `BenchmarkRuntimeSessionRun` with alternating batch sizes and sequence lengths. Consider bounded session-local backing reuse only if allocation and RSS measurements justify it. Preserve exact tensor shapes, native lifetimes, failed-construction cleanup and output validity through pooling; never retain an unbounded tensor per shape.
- For padding/copy costs, measure single rows and mixed batches. Preserve explicit mask zeroes, absent-mask semantics, batch-only zero padding and legacy all-one masks. Reused storage must not expose previous tokens.
- For text-key costs, measure short and long hit/miss commands including actual key construction. Reuse a computed key across probes and insertion if material; retain post-restore lookup, cache accounting, key bytes and owned values. Do not remove the second probe based on miss counts.
- For dispatch costs, compare small cached twins with misses and larger commands. Preserve bounded parallelism, the shared deadline, ordered nulls, truncation, per-leg monitoring and both reply formats. Do not serialize independent models to save a goroutine.

Exercise each candidate separately against the unchanged baseline with the same corrected driver, then measure the retained combination. Predeclare the primary metric and guard cells from the profile. Use at least five interleaved paired samples after warmup, report medians, ranges, sample counts and paired deltas. Use the largest absolute paired A/A delta for that cell and metric as the noise band. Keep a change only when its median benefit exceeds that band, at least four of five pairs improve (or 80% for more samples), and a representative end-to-end latency, throughput or server CPU metric improves. A microbenchmark alone is insufficient. Reject new errors, extra drops, reply drift, or repeatable tail, throughput or memory regressions beyond control noise; keep existing reference tolerances in force as well. Increase sample size for unstable tails rather than claiming a p99 win from the two-second smoke default. If no safe change qualifies, report the measured limit and discard speculative runtime edits.

## Risks / Trade-offs

- [Driver overhead can hide server gains] → Measure the load generator separately, reuse prepared requests and validate with a separate server process. Flag client-limited cells.
- [Different batch composition changes timing and floating-point output] → Compare exact bytes for equivalent deterministic inputs and fixed shapes; preserve existing determinism probes, pinned tolerances and degradation rules. Verify sequential and twin results and mixed failure slots.
- [Local findings may not transfer to deployment] → Label diagnostic results by machine and model; require qualified matching Linux ARM64 evidence for production claims. Keep profile files and generated bundles out of source control.

## Migration Plan

Land measurement corrections before comparing runtime variants. Identify corrected reports and require fresh baselines for changed workloads; preserve old records as historical only. Document commands, evidence, discarded experiments and remaining limits. Runtime patches can be reverted independently of the corrected tooling; no wire, snapshot or operator configuration migration is required.