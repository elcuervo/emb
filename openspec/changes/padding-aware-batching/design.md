# Design

## Context

`internal/pipeline/batcher.go` drains ready requests into a window. Both inline and asynchronous tokenization feed the same append decision. The token ceiling counts real tokens; `PadEncodings` actually allocates and runs `rows × longest encoded length` slots. A request can contain several rows, and the batcher must return exactly one response to that request. `max_batch_tokens: 0` explicitly selects count-only behavior.

## Goals / Non-Goals

**Goals:** Avoid extra padded slots caused by mixing differently sized requests, with constant work per append after encoding and no new waiting period. Leave efficient batches intact.

**Non-Goals:** No length-sorted queues, added tokenization, splitting requests across windows, new operator knob, change to admission weights, calibration or ONNX tensor lifetime. No dependence on caching or concurrent miss sharing.

## Decisions

### Compare joining with dispatching separately

Use the row count and longest post-truncation `InputIDs` length already observed while encoding each request, not word counts, source bytes or the sum of its attention mask. For current batch `(r, L)` and candidate request `(s, M)`, estimate separate dispatch costs as `S = rL + sM` slots. Combining costs `J = (r+s) × max(L,M)`. Compare only `J−S` at this boundary: actual costs may be lower after separating incompatible rows within the window.

For a nonempty token-budgeted batch, close the window before the next item when `J−S ≥ 32` slots **and** `J−S > S/4`. Start with this explicit hypothesis, not a hardware constant inferred from the prior experiment. The floor preserves small bursts such as the existing `{1,1,5}` seven-token test. The ratio protects nearly uniform large batches. A 16-token row and a 128-token row add 112 slots to 144 separate slots and split in either order; two 128-token rows add none. Compare with integer arithmetic that cannot wrap on supported dimensions. A hard cap of 128 real tokens would unnecessarily split those two equal rows.

### Protect the reduction order (candidate B)

On the observed ARM64 CPU kernel the first differing operation for 13 → 16 was the first attention softmax. Moving a scalar tail into a full four-lane group after an earlier vector can change the sum. In positive-budget windows, a maximum width `n > 4` not divisible by four limits the joint width to `n | 3`. Check both the queued prefix and the incoming request. This is a dispatch rule, not a replacement for the provider's load-time probe.

Keep multi-text commands whole for window admission. If a shorter row would cross its own limit, group such rows by limit inside the closed window. For a window containing two or more multi-text commands and no single-text requests, group the remaining rows by width to avoid padding an entire window to one long row. Starting at the window maximum, halve the ceiling while the row is at most half that ceiling and at least 32 slots shorter. Each halving selects a narrower group. This adds at most logarithmically many optional groups without introducing another wait. Lone commands and mixed single/multi-text windows keep only the mandatory reduction groups.

Execute groups in first-occurrence order. Charge each physical run once and scatter embeddings back to input positions. Sum only participating runs' phases once per command. Recheck cancellations before subsequent admissions and discard partial output on any error without poisoning independent commands.

### Bound CUDA launches separately from CPU padding

Select the policy by resolved provider, including `auto`. CPU reduction boundaries are not CUDA constraints. On CUDA collect up to the existing real-token, count and time bounds. For multi-text windows consider just one partition at half the maximum width. Require at least 512 saved slots and 25% of the original padded size to justify a second launch. Coalesce single-text traffic and preserve count-only mode.

Set `use_tf32=0` on CUDA sessions. A different arithmetic mode can affect even solo outputs, so invalidate CUDA snapshot fingerprints without changing CPU fingerprints. Keep the configured tolerance. Check wider uniform and mixed batches against solo output before enabling CUDA batching, degrading to the existing one-row path on failure.

### Keep the existing dispatch loop

Apply the rule only to active batching with a positive effective token ceiling, after the existing count and real-token constraints. Treat it as another window bound, not a replacement timeout. Keep the current ready-item order, flush the existing prefix once and carry the triggering request whole into the new window. No looking ahead, bypassing long requests or waiting for a compatible request. Honor idle drain, timeout, count saturation and immediate dispatch of a lone oversized item. Track shape in batch-local scalars, reset on every flush including canceled-only windows, and do not let known-canceled work force a split. Keep normal tokenization errors local to the requester.

Preserve the existing per-run CPU admission, deadlines, busy accounting, result offsets and close/drain protocol. Recompute actual successful rows, tokens and processed slots from live work at dispatch, not the admission estimate. Leave `EMB.INFO`'s configured maximum and cumulative efficiency definition unchanged. Compare per-window counters directly in tests; do not subtract rounded efficiency ratios to estimate savings.

### Validate independently of request synchronization

Earlier exploratory Darwin ARM64 measurements used two CPU models, MiniLM and BGE, each with one eight-thread session, spinning off, length cap 128, process budget 16, 1 ms windows and 32 requests per window. A shuffled set of 96 unique 8/40/160-word inputs repeated over five paired runs improved from median 35.58 to 58.28 twins/s with a fixed 128-token cap, at 168.05 versus 107.97 server CPU ms/completion. This is a control, **not** a measurement of the proposed rule. Contiguous client ranges can synchronize length cycles and hide waste.

Use identical binaries except for the dispatch policy, with caches disabled and the validated `bench/fargate/load.rb` twin driver at pipeline 1. Compare unchanged 16,384-token windows, unchanged code pinned to 128, and the candidate at 16,384. Fix corpus bytes and compare sorted corpus digests across orders. At eight clients test seeded shuffle (primary), staggered lengths, client-aligned lengths, uniform short and uniform long; also run one client, single-model and multi-text controls. Warm both models outside measurement. Verify actual width, sessions, determinism, backend, equal real tokens and completed work. Record model/tokenizer digests, build IDs, host verdict, limits, per-model runs, real and padded slots, CPU/completion, throughput, p50/p95/p99, RSS and Go allocations. Use separate diagnostics for shape counts; exclude instrumentation from acceptance timing.

Run at least five adjacent same-build pairs per cell and define noise as the largest absolute paired delta per metric. Then interleave at least five baseline/candidate pairs, alternating order. Require median paired CPU/completion reduction and throughput improvement of at least 10% each on shuffled input, each beyond its noise band and favorable in at least four of five pairs, with fewer padded slots for identical real tokens. Require the same direction on staggered traffic. Reject repeatable regressions beyond noise (>5% throughput loss or CPU increase, >10% p95 or RSS increase) on controls, new errors, drops, missing replies or changed embeddings. Extend noisy or short samples before drawing conclusions; do not extrapolate to a qualified host or claim a p99 win from sparse samples.

## Risks / Trade-offs

- **More ONNX launches offset fewer slots** → compare actual CPU and throughput, not just efficiency. Preserve homogeneous batching and reject a rule failing the controls.
- **Queue timing changes cancellation or result ownership** → gate both tokenization modes with `gatedTok`, `gatedSession` and observed queue state, not wall-clock sleeps. Check cancellation during a prefix run and shutdown with a carried item.
- **Provider-specific costs** → preserve existing CPU byte equality and non-CPU tolerance contracts and never enable batching on a failed probe. Label unavailable provider measurements explicitly.

## Migration Plan

No configuration migration. Document the added dispatch bound and unchanged zero-budget behavior. Deploy only after passing the comparisons and existing compatibility checks. Revert the append decision and its shape tracking to roll back; do not globally lower the token budget as a fallback.
