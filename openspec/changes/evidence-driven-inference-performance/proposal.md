# Proposal

## Why

The documented two-model `EMB.MULTI` benchmark enables caching but repeats a literal `__rand_int__`, and the local pair harness counts attempted calls as ONNX rows. Neither establishes the cost of uncached inference, so selecting a production optimization from those results risks improving the wrong workload.

## What Changes

- Correct the twin-model recipe and Fargate `unique-text` workload. Vary text across cold requests, keep it identical across both models in a twin request, and verify the intended cache behavior. Qualify the historical throughput claims rather than treating them as a baseline.
- Extend the existing Go benchmarks to exercise the actual `EMB.MULTI` command alongside single and paired `EMB` controls. Warm models and cache outside measurement, validate replies, and distinguish completed work, cache hits, inferred rows, runs, drops and errors.
- Profile the corrected workloads before modifying production code. Rank costs by their contribution to end-to-end latency or CPU, then make isolated changes to the highest-impact demonstrated bottleneck in the existing server, pipeline or ONNX session path. Add a focused benchmark for every retained change.
- Compare identical workloads before and after, including tail latency, throughput, CPU, allocations and memory. Reject changes that fail correctness checks or do not beat measurement noise; report unresolved native or host limits rather than changing defaults speculatively.

## Capabilities

### New Capabilities

None.

### Modified Capabilities

- `redis-benchmark-metrics`: Reproducible twin-model measurements distinguish real inference from cache hits and preserve the same input across both legs.
- `fargate-benchmark-harness`: Unique-text cells actually vary inputs and cannot be compared with cells produced by the old fixed-input method.
- `performance-validation`: Local inference measurements validate replies and work counts, and optimization evidence separates repeatable improvements from noise and unsupported claims.

## Impact

Benchmark tooling in `bench/tune-execution.sh`, `bench/fargate`, `internal/server` and relevant Go benchmark files; reproduction and interpretation in `BENCHMARK.md` and `docs/performance-validation.md`. Corrected measurement semantics require fresh comparable baselines. Production edits are limited to measured hot paths. No new service, public profiling endpoint, model transformation, scheduling policy, RESP change, cache format change or dependency is proposed.