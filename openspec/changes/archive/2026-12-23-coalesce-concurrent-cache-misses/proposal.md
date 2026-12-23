# Proposal

## Why

Concurrent callers can all miss the same embedding before the first result reaches the cache. In five local eight-client bursts, MiniLM and BGE inferred 755 rows for 160 distinct cold model/text keys; 595 rows (79%) repeated work, not a measured speedup available to every workload.

## What Changes

- Share outstanding cache-enabled text inference within one server across `EMB`, `EMB.MULTI` and scripted `emb.embed`. Keep cached replies and the disabled-cache path independent of this coordination.
- Preserve response order, byte and format guarantees, per-command admission deadlines, restored-cache hits, flush behavior and partial failures. Keep multi-text miss submission grouped and do not change batch composition where results may depend on it.
- Bound outstanding shared work, release waiters on every terminal path and never cache errors. Distinguish shared completions from hits and physical inference in measurements.
- Require measured improvement on repeated cold keys without penalizing distinct misses or warm hits. Keep the batching policy fixed for this evaluation.

## Capabilities

### New Capabilities

None.

### Modified Capabilities

- `lru-cache`: Concurrent misses for eligible text keys share one outstanding computation with independent caller lifetimes and correct accounting.

## Impact

Affects text dispatch, cache coordination and benchmark attribution in `internal/server`, plus concurrency tests and operator guidance. No new command, reply field, persistent cache format, cross-process coordination or dependency. Image inference and cached script results are out of scope.
