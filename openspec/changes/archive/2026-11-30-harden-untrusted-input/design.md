# Design

## Context

See `proposal.md` — Why. Current constraints that shape the fix:

- `script.Convert`/`EncodeReply` walk a `lua.LValue` recursively with no depth state; `json.encode` has a second recursion in `luaValueToAny`. `EncodeReply` runs after `PCall` returns, so gopher-lua's own call-stack guard does not cover it.
- `embedImages` sizes decode workers as `min(GOMAXPROCS, len(chunk))` and applies `max_image_pixels` per header; the pixel cap is not a memory budget.
- `persistenceControlAllowed()` already encodes the house rule for "an exposed, unauthenticated listener must not do dangerous control" and is applied to `cache_file`/`EMB.SAVE`.

## Goals / Non-Goals

**Goals:** make the three failure classes cost-bounded with no new configuration surface.

**Non-Goals:** a Lua allocation ceiling, decode timeouts, TLS/auth defaults, and the documented `:6379` default listener.

## Decisions

**Depth counter, not cycle detection.** A depth parameter rejects cyclic tables *and* deeply nested acyclic ones with one integer; a visited set would miss the second and adds per-call state. Limit is 200, matching gopher-lua's call-stack limit, so a value that converts is one a script could have built without hitting Lua's own guard. Applied as a small `depth int` parameter in both walkers rather than a shared generic walker: the two encoders have different output types and a shared abstraction would be larger than the two guards.

**Decode budget from declared dimensions, not from the cap.** Measured on an M4/10-core host: `DecodeConfig` is 1.2 µs and 18 KB for a 12 MP JPEG; `Decode` is 43 ms and 18 MB; a full `Tensor` is 365 ms and allocates ~192 MB. Live footprint is ≈8 B/px (decoded source + NRGBA copy), so 12 MP ≈ 96 MB. Sizing workers from `max_image_pixels` (the cap) would give every default-config command 3 workers — a 3.3× throughput loss on 2 MP images — because the cap is 33.5 MP even when the images are small. Instead, one header-only pass yields the largest declared image in the chunk, and `workers = min(GOMAXPROCS, budget / (largestPixels × 8))` with `budget = min(96 MiB × effective CPUs, EffectiveMemoryLimit()/4)`. A 2 MP chunk keeps 10-way concurrency; a 33.5 MP chunk drops to 3. Alternative considered: a byte-weighted semaphore keyed on each header — equally bounded, better on mixed chunks, ~20 more lines. Revisit if mixed-size image batches become common.

**Reuse the existing memory probes.** `registry.EffectiveNumCPU` and `registry.EffectiveMemoryLimit` already model cgroup quota and container memory for worker autotuning; the image budget uses them instead of adding another probe.

**Reuse `persistenceControlAllowed()` for the caps.** Same threat model (exposed, unauthenticated control), one helper, and it keeps `0 = unlimited` valid for the operators who are allowed to use it. Alternative rejected: rejecting `0` outright — contradicts the documented semantics for authenticated deployments.

## Risks / Trade-offs

- [A mixed-size chunk is sized by its largest image] → homogeneous batches are the normal case; a byte-weighted semaphore is the documented alternative if that changes.
- [The per-CPU budget assumes a 12 MP-class image] → it is exactly the measured live footprint; a larger image is throttled, never rejected.
- [Pre-existing allocation churn: `Tensor` performs ~2 allocations per source pixel (192 MB allocated for a 12 MP image)] → not introduced here; the concurrency bound reduces peak GC pressure. Out of scope for this change.
- [A remote unauthenticated operator loses cap changes] → the error names the password/loopback requirement; docs updated in the same change.
- [Depth 200 rejects a legitimate deep reply] → no current reply shape approaches it; the error names the limit.

## Migration Plan

No data or config migration. `CONFIG SET` for the five caps on exposed unauthenticated listeners starts failing; document it under the existing persistence-gate paragraph.
