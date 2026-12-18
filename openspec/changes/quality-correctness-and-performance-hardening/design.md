# Design

## Context

See `proposal.md` for the fourteen audit findings. Relevant existing machinery: `imageproc.Plan.Tensor` is shared by native and scripted image calls; `server.embedImages` sizes decode workers per chunk; `permit.Budget` already supports weighted process-wide, context-aware admission and an oversized-alone case. The cache uses shard locks and an atomic mutation generation; the snapshot coordinator records a captured generation after asynchronously writing. The sandbox has one serialized RESP connection, a four-slot admission channel, and a separate HTTP parsing path. Its deployed bridge is updated by hand, not by static-site CI.

The existing `pad-output` spec deliberately requires all-one masks with `pad_output: true` for legacy SigLIP2 compatibility. The audit's claim that this setting itself is wrong was too broad: `PadEncodings` discarding an *explicit* zero mask is the defect, not the all-one legacy output. `telemetry-export` currently says failed payloads are dropped; the new contract discards payloads while retaining undelivered measurements. `cache-snapshots` says an active save is reused at shutdown; it is reusable only if its capture contains all drained changes.

## Goals / Non-Goals

**Goals:**
- Bound work and memory across concurrent requests on the existing process, without new settings or dependencies.
- Preserve wire formats, cache keys and snapshots, legacy model output, live connection semantics outside overload/uncertain retry, and explicit operator disablement of image caps.
- Cover the races and adversarial cases with deterministic tests; measure hot-path changes against the established benchmarks on qualified hosts where relevant.

**Non-Goals:**
- A distributed image scheduler, durable rate-limit store, multi-connection sandbox pool, automatic retries for ambiguous writes, new model-download policy knobs, or unrelated inference refactoring.
- Guaranteeing an OS-level RSS ceiling when users explicitly disable pixel caps or load model weights outside the decode budget. The existing decode-footprint estimate remains a bound on admitted *estimated* decode work, not on all allocations in the process.

## Decisions

### 1. Bound the actual image resize before allocating it (finding 1)

In `internal/imageproc/imageproc.go`, check the result of `targetSize` from decoded dimensions before `toNRGBA` or `image.NewNRGBA`, using overflow-safe multiplication and the same effective `MaxPixels` limit used for decoding. Return `ErrTooLarge` from `Plan.Tensor` for an intermediate that exceeds the cap. Do not change `TensorFromImage`'s output contract or the resize algorithm for accepted images. Because `Plan.Tensor` serves both native and `emb.image.preprocess`, one check closes both paths. Alternative—crop the source before resizing—risks changing interpolation and reference-model parity.

### 2. Honor explicit masks without changing the legacy mode (finding 2)

Make `pipeline.PadEncodings` copy the `Encoding.AttentionMask` for each original row and leave only newly padded positions zero. Make `RefTokenizer.Encode` supply ones across all positions when `padOutput` is true, matching `openspec/specs/pad-output/spec.md`; the normal mode still supplies masks for real tokens only. ONNX and mean pooling already use the same padded mask in `runEncodings`. Verify a deliberately zero-masked encoding changes pooling and ONNX inputs while fixed-length SigLIP2 embeddings remain byte-compatible. Alternative—set padded legacy positions to zero—would contradict the existing spec and break model compatibility.

### 3. Give image decode one shared weighted admission budget (finding 4)

Use the existing `permit.Budget` rather than a new queue implementation. Resolve the server-wide capacity from the current CPU/memory-derived image budget, admit each valid image's estimated decode footprint before pixel allocation, and release it as soon as its preprocessing tensor is ready or fails. Native image chunks keep their current per-command worker ceiling; scripted `emb.image.preprocess` also acquires the same server-owned permit (and `emb.image.embed` reaches the native path). A single image larger than the budget is admitted alone, not alongside other decodes. Use the request context and a finite waiter bound so an explicitly unbounded admission timeout does not create an unbounded decode wait queue. Invalid headers still fail their own slot; do not hold permits while waiting for ONNX inference or caching. Alternative—lower the global `max_concurrent_requests`—would throttle text commands and not account for variable image size.

### 4. Preserve cache mutations across both snapshot races (findings 3 and 6)

Read `Cache.generation` immediately before walking shards in `Cache.Snapshot`; leave shard capture and key ordering unchanged. The recorded generation can be older than some captured entries, causing only a redundant later save. In `snapshotCoordinator.Shutdown`, wait for any running save within the existing shutdown context, then recheck `dirty()` and run a final save if shutdown saving is enabled and time remains. Do not queue periodic saves, change manual `EMB.SAVE` single-flight behavior, or restart a failed save without a dirty generation. Tests gate a writer on an already-captured shard and gate a periodic save while an admitted request inserts after capture but before drain. Alternative—hold every cache shard lock across capture—would stall requests and violate the existing snapshot performance contract.

### 5. Repair incomplete cached repository models (finding 7)

`registry.downloadModel` currently returns as soon as the expected graph or a selected quantized graph exists. Before returning, check locally required supporting artifacts: tokenizer for text-capable repository-backed models and each external initializer recorded by the selected cached graph. Reuse the downloader's atomic per-file publication to fetch missing artifacts using the selected graph's repository/subfolder and configured explicit file where applicable. Keep existing files untouched; distinguish genuinely absent optional files from failed transfers and filesystem errors. Do not require a tokenizer for an image-only model. Tests use a local HTTP server, a cached graph, missing sidecars, quantized filenames, and a no-network complete-cache case. Alternative—always re-download the model—makes every restart depend on the Hub and defeats caching.

### 6. Keep a not-yet-admitted batch item for the next run (finding 8)

Check the next item's token count *before* appending it to a non-empty batch; when it would cross `maxBatchTokens`, flush the current batch and carry that item into the next window. Preserve one oversized command as its own batch, the count cap, idle flush, zero-budget mode, async tokenization, each request's reply channel, and actual tokenization-completion order where asynchronous producers finish differently. Add gated tests for two four-token requests with budget five, an oversized head/follower, and errors during producer handoff. Alternative—split one command into separate inference runs—changes API work grouping and the existing spec.

### 7. Respect deadlines at image-session lease (finding 9)

In `ImageResources.runTimed`, select between `r.idle` and `ctx.Done()` before marking a session busy. Keep the test-only nil-idle path and release the leased session exactly once after an admitted run; map cancellation through the existing admission error surface. The run itself remains non-preemptive once admitted. Alternative—wait for a lease and rely on the later CPU gate to notice expiry—can retain an expired request indefinitely.

### 8. Commit telemetry baselines only on delivered exports (finding 10)

Capture the current snapshot, encode against the last successfully delivered snapshot, and replace `prev`/`prevAt` only when the sender succeeds. Preserve the no-counter-delta first-successful-export rule; a failed *first* measurement cannot establish a delivered baseline. Serialize final shutdown export with any in-flight periodic export to prevent baseline rollback, still honoring the shutdown context. Failed payload bytes need not be retained: counters and histograms are cumulative in the server snapshot, so the next successful delta can recover their changes. Alternative—queue failed OTLP payloads—adds memory and delivery ordering complexity.

### 9. Admit public sandbox requests before body work (finding 5)

After origin and method checks, call the existing rate limiter on the caller key before JSON decode. Preserve `Bridge.Execute`'s direct-call charging by routing both HTTP and direct calls through the existing execution path with exactly one admission decision; shape validation and work charging remain after parsing and binary decoding. Malformed input spends rate but no inference work. Alternative—rate-limit only valid decoded commands—continues to let invalid traffic bypass the bound.

### 10. Align sandbox slots and remove ambiguous retries (findings 11 and 12)

Set the default concurrent command slot count to one while `roundTrip` retains one connection under `b.mu`; retain the configurable limit for other deployments and the nonblocking status-probe behavior. In `send`, distinguish negotiation/dial failures before writing the command from command-write, flush, and reply-read failures: only the former can transparently reconnect. RESP's buffered writer may flush while composing a large command, so even `WriteArgv` failure is ambiguous. An ambiguous failure closes the connection and returns unavailable; a subsequent visitor request gets a fresh connection and normal admission. Tests use a fake server that executes once and drops its reply, plus an idle disconnect before command send. Alternative—idempotency tokens—requires a new server protocol and storage for a read-only showcase.

### 11. Make many-client rate checks and multi-output cache hits cheap (findings 13 and 14)

Under `limiter.mu`, test the global bucket before inserting a previously unseen client bucket; keep known-client precedence and rate accounting intact. Sweep idle clients at most once per fixed interval when the map is above its existing threshold, triggered by requests rather than by a new goroutine. In `embedImages`, call existing `imageCacheKey(model, bytes, "")` once per image when cache is enabled and append output names for all lookups and writes; retain per-output keys and hit/miss accounting. Save the prefix for misses so a cache lookup followed by inference does not rehash the same bytes. Alternative—changing cache-key encoding—would invalidate persisted entries for no gain.

## Risks / Trade-offs

- [Shared image gate can move contention to a new queue] → Reuse bounded, context-aware `permit.Budget`; keep native per-command worker cap and validate concurrency without sleep-based timing assertions. The existing 8-byte-per-pixel estimate is approximate and does not cap model/session memory.
- [Rejecting extreme aspect ratios changes accepted input] → Fail only that image, preserve replies for other slots, and test that accepted tensors remain byte-identical.
- [Legacy padding vectors might change when masks are propagated] → Generate the specified all-one legacy mask at the tokenizer boundary and run fixed-vector parity tests before release.
- [Batch boundary refactor can drop or duplicate a tokenized request] → Gate both serial and async producer paths and assert exactly one reply and one run membership per request.
- [Shutdown may perform one additional save and consume remaining grace time] → Recheck dirty only after the overlapping save; never exceed the existing context or weaken atomic replacement.
- [Failed OTLP sends can produce a larger recovered interval or duplicate accepted data] → Retain measurement baselines until a successful response, serialize shutdown flush, and state that ambiguous transport failure cannot guarantee exactly-once delivery.
- [Single-slot sandbox returns more 429 responses] → This is intentional and documented; it prevents hidden queues and keeps the live terminal responsive under overload.
- [Remote model metadata or cached graph cannot be read] → Fail load with the underlying error rather than silently accept a partial model.

## Migration Plan

1. Implement and run targeted deterministic regressions for each finding in a development shell; run the whole Go test suite after downloading required model fixtures. Verify server behavior through a local RESP command and sandbox behavior through the local bridge.
2. Run `just lint`, `just deadcode`, and relevant performance checks. Image/cache microbenchmarks run on the same host before and after; existing `just bench-smoke` exercises real model admission, while absolute budgets require the qualified reference host documented in `docs/performance-validation.md`.
3. Update docs and `CHANGELOG.md`; deploy the server and bridge together for the sandbox. A change under `website/repl` requires manual `just sandbox-deploy` after review; static-site deployment does not update `cli.emb.is`.
4. Rollback by restoring the previous server/bridge binaries and configuration. No persistent file, cache-key, or wire migration is required; rate and retry behavior reverts with the bridge binary.
