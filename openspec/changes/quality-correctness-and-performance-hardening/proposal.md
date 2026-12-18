# Proposal

## Why

The quality audit found fourteen concrete correctness, memory-safety, load, and avoidable-work issues across the inference server and public sandbox. At concurrent production load, a valid image can exhaust memory, cache persistence can silently miss changes, and admission limits do not consistently bound work; these deserve one explicit, testable hardening plan.

## What Changes

The numbers retain the audit finding IDs so each concern remains traceable through design and tasks.

- **1 — Image resize allocation:** Reject a center-crop preprocessing plan when its *intermediate resized image*, not just its decoded input, exceeds the image pixel budget; report a per-image size error without taking down other requests.
- **2 — Attention-mask handoff:** Preserve each tokenizer-provided attention mask through batching and pooling. **Compatibility correction:** `pad_output: true` is explicitly specified to attend to all positions, including fixed-length padding, for legacy SigLIP2 parity; the tokenizer must continue supplying all-one masks for that mode. Do not change existing SigLIP2 vectors while repairing generic mask propagation.
- **3 — Snapshot generation:** Record the mutation generation before shard traversal, so a write missed by capture cannot be recorded as persisted.
- **4 — Cross-request decode memory:** Share the existing CPU/memory-derived decode budget among concurrent native and scripted image preprocessing calls, not only among workers of one command. Preserve the per-image and per-command bounds and the one-oversized-image exception where it is safe.
- **5 — Sandbox invalid-input admission:** Spend a caller's rate token before parsing and decoding `/api/exec` bodies, without charging admitted valid calls twice. Keep refusal and CORS response contracts.
- **6 — Shutdown persistence:** After an overlapping save finishes, recheck for mutations made before request drain completed and, if dirty and time remains, save once more; preserve single-flight saves and the bounded shutdown context.
- **7 — Incomplete model downloads:** Verify required local model artifacts even when a cached graph exists; repair absent tokenizer or external data rather than treating the graph alone as a complete model. Retain legitimate cached image-only models without a tokenizer and existing quantized artifact selection.
- **8 — Token-budget batching:** Do not add a queued request that would push a multi-request batch beyond `max_batch_tokens`; preserve request order, idle flush, async tokenization, count-only mode, and the specified indivisible oversized-command exception.
- **9 — Image session deadline:** Make the wait for a free image session honor the request's admission context without interrupting a run that was already admitted.
- **10 — Telemetry delivery accounting:** Advance the reference snapshot for delta counters and histograms only after a successful export. Keep endpoint failures isolated, sends bounded, and unsuccessful payloads unqueued; a later successful export includes measurements not previously delivered.
- **11 — Sandbox concurrency (BREAKING overload behavior):** Align the default admitted command slots with the one serialized upstream connection so a busy sandbox refuses excess work promptly rather than leaving it queued outside the upstream deadline.
- **12 — Post-send retry (BREAKING failure behavior):** Retry a lost sandbox connection only when failure occurred before the command could have been sent; an uncertain write or lost reply returns an unavailable error rather than executing inference again.
- **13 — Limiter cost:** Avoid creating client buckets when the global limit already refuses a request, and expire idle buckets without scanning all clients on every request above the threshold. Preserve per-client and global rate semantics.
- **14 — Multi-output cache hashing:** Reuse one image digest across per-output cache lookups and writes without changing key bytes, cache identity, hit/miss accounting, or scripted/native cache sharing.

## Capabilities

### New Capabilities

None. These harden existing surfaces rather than introduce a new product feature.

### Modified Capabilities

- `image-embeddings`: Intermediate allocation cap, server-wide decode budget, context-aware image session lease, and unchanged multi-output cache identity with one digest computation.
- `pad-output`: Tokenizer and batching mask ownership is explicit while the existing all-one legacy `pad_output: true` output remains compatible.
- `token-budget-batching`: A multi-request run must fit the token cap before the next request is admitted, apart from the existing indivisible oversized-command case.
- `cache-snapshots`: Dirty generation cannot get ahead of capture, and a save that overlaps draining does not suppress the final dirty shutdown save.
- `huggingface-model-download`: Cached partial model directories are repaired without breaking quantized or image-only loads.
- `telemetry-export`: Failed sends do not consume delta baselines, while payload failures remain isolated and bounded.
- `sandbox-service`: Malformed requests spend rate capacity, serialized commands receive prompt busy replies, post-send failures do not replay inference, and many-client floods do not degrade limiter work per request.

## Impact

- Code: `internal/imageproc`, `internal/pipeline`, `internal/tokenizer`, `internal/registry`, `internal/server`, `internal/telemetry`, `internal/hfhub`, and `website/repl`.
- Tests: deterministic adversarial image dimensions and concurrent decode admission; attention-mask and legacy parity; gated snapshot/shutdown races; partial model download recovery; batch token boundaries; image-session deadline; failed OTLP send recovery; sandbox malformed-body, many-client, serialization, and lost-reply behavior; cache-key and multi-output hashing equivalence.
- User-facing behavior: malicious or extreme images may now fail early; overloaded sandbox calls may return capacity errors instead of waiting; ambiguous upstream transport failures may return unavailable rather than transparently replaying a command. No RESP wire format, snapshot format, model config key, cache key, dependency, or new default telemetry endpoint is proposed.
- Documentation: update image limits, cache persistence, sandbox operations and configuration, batching, model downloads, telemetry reliability, and `CHANGELOG.md`. The sandbox bridge under `website/repl` is manually deployed: after implementation, `just sandbox-deploy` is required to update `cli.emb.is`; static-site CI alone does not deploy it.
