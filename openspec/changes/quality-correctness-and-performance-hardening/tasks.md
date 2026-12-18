# Tasks

The finding numbers in parentheses match `proposal.md`; complete each group with its own regression tests and documentation before moving to the next independent group. Run Go commands inside `nix develop`.

## 1. Image allocation, shared decode admission, and cache work

- [x] 1.1 (1) Bound center-crop intermediate dimensions in `internal/imageproc/imageproc.go` before allocation, including overflow-safe size arithmetic; verify a valid extreme-aspect image fails with `ErrTooLarge` while a sibling valid image still succeeds and accepted tensors match the current golden vectors.
- [x] 1.2 (4) Reuse the existing weighted `permit.Budget` to share the CPU/memory-derived image decode budget across native image commands and scripted image preprocessing, while retaining per-command worker sizing and the oversized-alone case; verify gated simultaneous commands never exceed the shared estimated footprint and normal uncontented worker throughput remains unchanged.
- [x] 1.3 (4) Ensure decode-gate waits honor request cancellation and have a finite queue bound even when `admission_timeout: 0`; verify a saturated gate refuses excess work and releases every permit on decode error and cancellation without a sleep-based test.
- [x] 1.4 (9) Make `ImageResources.runTimed` abandon a wait for a free session when its admission context expires, preserving already-admitted runs; verify a gated all-sessions-busy request returns the existing busy error by its deadline and the next request can reuse the released session.
- [x] 1.5 (14) Hash each image once per `embedImages` call with caching enabled and reuse its existing key prefix for every output and post-inference write; verify byte-for-byte cache-key identity, independent partial-output hits, shared scripted/native cache hits, and no digest work when caching is disabled.
- [x] 1.6 Update `docs/image-models.md`, `docs/configuration.md`, and the image section of `CHANGELOG.md` for intermediate caps and shared decode admission; verify the documented per-image error and bound agree with image tests.

## 2. Tokenization and batch boundaries

- [x] 2.1 (2) Preserve provided attention masks in `pipeline.PadEncodings` and have `RefTokenizer.Encode` supply all-one masks for legacy `pad_output: true`; verify zero-mask positions stay zero through ONNX input and mean pooling, while fixed-length SigLIP2 reference vectors remain byte-identical.
- [x] 2.2 (8) Flush a non-empty batch before appending a request that would exceed `max_batch_tokens`, carrying that item into the next run; verify gated five-token-cap/four-plus-four requests, the indivisible oversized command, serial/async handoffs, zero-budget mode, and exactly one correctly attributed reply per request.
- [x] 2.3 Document the explicit-mask versus legacy-padding contract and the exact batch token boundary in `docs/configuration.md` and `CHANGELOG.md`; verify examples and statements match `pad-output` and `token-budget-batching` delta scenarios.

## 3. Cache capture and shutdown persistence

- [x] 3.1 (3) Capture the cache generation before walking its shards and keep the snapshot's descriptor/encoding path unchanged; verify a gated write into an already-captured shard remains dirty for a later periodic save, while an unchanged cache skips redundant saves.
- [x] 3.2 (6) Wait for an overlapping save during shutdown, then recheck dirty generation and save it within the remaining context only if needed; verify gated save/request/drain ordering, clean overlap, disabled shutdown saving, and deadline expiry preserve atomic snapshot behavior.
- [x] 3.3 Update `docs/operations.md`, `docs/configuration.md`, and `CHANGELOG.md` to describe capture consistency and final-save timing; verify the claims against the gated snapshot and shutdown tests.

## 4. Cached model artifact recovery

- [x] 4.1 (7) Validate required tokenizer and graph-recorded external-data files on the cached-graph path in `registry.downloadModel`, repairing missing artifacts via atomic per-file download without re-fetching a complete graph; verify local HTTP fixture cases for missing tokenizer, missing split weights, transfer failure, non-absence stat errors, image-only models, quantized graphs, and complete offline caches.
- [x] 4.2 Update `docs/configuration.md` and `CHANGELOG.md` with cached-model repair and failure behavior; verify the documented model boot scenarios against the new registry/HF Hub tests.

## 5. OTLP delta recovery

- [x] 5.1 (10) Commit exporter `prev`/`prevAt` only after a successful send, including histogram baselines and final shutdown export serialization; verify a fake sender's success/failure/recovery sequence includes measurements since the prior successful baseline, first successful export omits invented sums, and shutdown stays bounded. A transport failure after endpoint acceptance may cause overlapping delivery; no exactly-once guarantee.
- [x] 5.2 Update the telemetry section of `docs/operations.md` and `CHANGELOG.md` to distinguish discarded failed payloads from retained undelivered measurements and explain ambiguous delivery; verify recovery semantics against the fake-sender test.

## 6. Public sandbox admission and reconnection

- [x] 6.1 (5) Rate-limit `/api/exec` before body decoding without double-charging `Bridge.Execute` or valid HTTP commands; verify malformed JSON, invalid binary shapes, global refusal, and valid commands spend the right rate/work tokens and preserve CORS/refusal envelopes.
- [x] 6.2 (11) Set default command concurrency to one while one upstream connection is serialized, preserving configurable limits and nonblocking status probes; verify a gated slow command yields a prompt capacity response to its concurrent follower and the next command succeeds once the slot is free.
- [x] 6.3 (12) Retry only failures known to occur before command send; close the connection and return unavailable on ambiguous `WriteArgv`, `Flush`, or non-timeout reply-read transport errors; preserve timeout/504 for a reply deadline. Verify a fake upstream that executes once then drops its reply is called only once, a reply timeout maps to 504, and a provably pre-send idle failure still reconnects.
- [x] 6.4 (13) Reject new client keys at exhausted global capacity and sweep idle buckets at a bounded cadence, preserving existing-client rate behavior; verify many distinct refused keys do not grow the map, rate precedence for existing clients, and idle entries expire without a full scan for each request.
- [x] 6.5 Update sandbox documentation, operator/deployment guidance, and `CHANGELOG.md` for immediate 429s, early malformed-input charging, and unavailable rather than replayed ambiguous commands; verify examples with the local bridge HTTP tests. Note that production `website/repl` changes require a separately approved manual `just sandbox-deploy`.

## 7. Integration verification

- [x] 7.1 In `nix develop`, fetch the documented model fixture if absent, then run `just test`, `just lint`, `just deadcode`, and `openspec validate quality-correctness-and-performance-hardening --strict`; verify every command completes successfully without weakening an existing test.
- [x] 7.2 Build and smoke the changed paths locally: send text and image RESP commands to a local `emb`, submit valid/malformed/concurrent requests through a local sandbox bridge, and verify expected vectors, per-slot errors, and prompt capacity replies.
- [x] 7.3 Compare image cache-hit hashing, decode admission, snapshot capture, and batching hot paths with same-host before/after benchmarks; run the applicable `just bench-smoke` real-model gate and record results. Use absolute regression budgets only on a qualified host per `docs/performance-validation.md`.

## Workflow follow-up

- After implementation review and explicit deployment approval, manually run `just sandbox-deploy` for `website/repl` changes and verify `cli.emb.is` readiness; static-site CI will not deploy the bridge.
- After implementation and review, archive the completed OpenSpec change using the normal archive workflow.
