# Proposal

## Why

The batcher counts real tokens but ONNX processes every row at the longest sequence length. In local MiniLM/BGE tests a fixed 128-token budget improved shuffled twin throughput by 63% in paired comparisons but reduced aligned throughput by 7.5%, so lowering the default for everyone would penalize efficient batches.

## What Changes

- Add a dispatch bound for token-budgeted text batching: start another run when combining the next whole request with the current batch would add substantial avoidable padding.
- Keep compatible requests together. Preserve command-level window limits and one ordered reply, but separate rows across incompatible softmax widths inside a closed window. Preserve admission and cancellation semantics, idle flush and the count-only behavior of `max_batch_tokens: 0`.
- Keep CUDA windows intact during collection, limiting launches instead of applying CPU reduction rules. Disable CUDA TF32 and extend the startup check to include wider batches. Preserve existing configuration defaults, model layouts, provider tolerances and wire formats.
- Validate against unchanged batching and the fixed-budget control with matching text sets in shuffled, staggered and aligned orders. Require measured CPU and throughput benefits under mixed traffic without material regressions on homogeneous or serial workloads.

## Capabilities

### New Capabilities

None.

### Modified Capabilities

- `smart-batching`: Bound avoidable padding across queued requests while retaining existing count, token and time bounds.
- `token-budget-batching`: Keep oversized commands alone in one window, permitting multiple physical runs when required for byte equality.

## Impact

Affects text batch formation and deterministic tests in `internal/pipeline`, benchmark workloads, and the batching guidance in `docs/configuration.md`. No new configuration key, protocol change, scheduler, model export, or dependency on cache miss coalescing.
