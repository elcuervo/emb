# lru-cache Specification

## Purpose
The embedding cache: a byte-budgeted LRU store of text and image embeddings so repeated requests skip inference, with hit/miss/eviction metrics, model-scoped invalidation, and snapshot persistence. The cache retains only what fits its budget and never serves a value that no longer matches the model that produced it.

## Requirements

### Requirement: Cache configuration

The server SHALL accept a cache configuration via the YAML `cache` field or the `-cache` CLI flag. The value SHALL be a string: empty (disabled), `"auto"` (auto-tune), a human-readable size (e.g., `"1GB"`, `"256MB"`), or a percentage of total system RAM (e.g., `"25%"`).

#### Scenario: Default is disabled

- **WHEN** neither `cache` in YAML nor `-cache` flag is provided
- **THEN** the cache SHALL be nil (no memory allocated, no overhead)

#### Scenario: Auto-tune from system memory

- **WHEN** `cache: "auto"` is set
- **THEN** the cache SHALL use `totalSystemMemory()` to estimate available memory
- **THEN** the budget SHALL be 20% of remaining memory after a 10% safety margin and a 25% model reserve (~13% of total RAM)
- **THEN** the budget SHALL be floored at 64MB and capped at 50% of total RAM
- **THEN** no fixed byte ceiling (e.g., 500MB) SHALL be applied

#### Scenario: Explicit size

- **WHEN** `cache: "1GB"` is set
- **THEN** the cache SHALL parse `"1GB"` via `docker/go-units.FromHumanSize()`
- **THEN** the cache budget SHALL be the parsed byte value

#### Scenario: Percentage size

- **WHEN** `cache: "25%"` is set
- **THEN** the cache budget SHALL be 25% of total system RAM (explicit operator choice, no auto margin applied)

#### Scenario: Invalid size

- **WHEN** `cache: "invalid"` or `cache: "150%"` or `cache: "0%"` is set
- **THEN** the server SHALL fail to start with a clear error message

### Requirement: Cache behavior

The cache SHALL store text embeddings keyed by `"txt:<model>:<sha256(text)>"` and return them on subsequent requests for the same `(model, text)` pair.

#### Scenario: Cache hit returns immediately

- **GIVEN** the cache contains an embedding for `(minilm, "hello world")`
- **WHEN** a client sends `EMB minilm hello world`
- **THEN** the server SHALL return the cached embedding without calling `GetOrInit` or `Pool.Embed`

#### Scenario: Cache miss runs inference and stores

- **GIVEN** the cache is empty
- **WHEN** a client sends `EMB minilm hello world`
- **THEN** the server SHALL run inference normally
- **THEN** the resulting embedding SHALL be stored in the cache
- **THEN** a subsequent `EMB minilm hello world` SHALL be a cache hit

#### Scenario: Partial hit with multiple texts

- **GIVEN** the cache contains an embedding for `(minilm, "hello")`
- **WHEN** a client sends `EMB minilm hello world`
- **THEN** the server SHALL return the cached `"hello"` embedding immediately
- **THEN** the server SHALL run inference for `"world"` only
- **THEN** both embeddings SHALL be returned in the correct order

#### Scenario: Cache hit on EMB.MULTI

- **GIVEN** the cache contains an embedding for `(minilm, "hello")`
- **WHEN** a client sends `EMB.MULTI minilm hello bge "some text"`
- **THEN** the `minilm:"hello"` embedding SHALL be served from cache
- **THEN** the `bge:"some text"` embedding SHALL run inference normally

### Requirement: Eviction

When the cache reaches its byte budget, the least recently used entries SHALL be evicted. After every successful insert or replacement with a positive configured budget, accounted live entry bytes SHALL NOT exceed that budget. Entry admission SHALL include the key, value, and existing per-entry accounting overhead. Values too large to fit by themselves SHALL be rejected before copying their payload or evicting any existing entry. Rejected writes SHALL leave values, LRU order, byte accounting, counters, and mutation generation unchanged. Existing non-positive internal budget behavior SHALL remain unchanged.

#### Scenario: Eviction on insert

- **GIVEN** the cache is at its byte budget
- **WHEN** a new text is embedded and its entry fits the budget by itself
- **THEN** the necessary LRU entries SHALL be evicted before the new entry is stored
- **AND** the eviction counter SHALL be incremented for each removed entry

#### Scenario: Oversized insert preserves useful entries

- **GIVEN** a positive cache budget and existing entries
- **WHEN** a new key and value exceed that budget including accounting overhead
- **THEN** the write SHALL be skipped before allocating an owned payload copy
- **AND** all existing entries, order, accounting, counters, and generation SHALL remain unchanged

#### Scenario: Oversized replacement preserves the old value

- **GIVEN** a cached key under a positive budget
- **WHEN** its proposed replacement cannot fit the budget by itself
- **THEN** the original value and recency SHALL remain unchanged
- **AND** no eviction, accounting, counter, or generation change SHALL occur

#### Scenario: Growing replacement evicts other least-recent entries

- **GIVEN** a cached key whose replacement fits the budget by itself but exceeds the remaining free space
- **WHEN** the replacement is stored
- **THEN** the replacement SHALL become most recently used
- **AND** other least-recent entries SHALL be evicted until live accounted bytes fit the budget
- **AND** byte, per-model, eviction, and mutation-generation accounting SHALL reflect the actual mutations

#### Scenario: Exact-fit and shrinking writes

- **WHEN** a write makes accounted bytes equal the positive budget, or replaces a value with a smaller one without exceeding the budget
- **THEN** the write SHALL succeed without unnecessary eviction
- **AND** previously captured snapshot values SHALL remain immutable

### Requirement: Metrics

The server SHALL expose cache statistics, scoped so that a caller can read one model's cache behaviour and the process's. `EMB.INFO <model>` SHALL report the counters of that model's own entries: `cache_hits`, `cache_misses`, `cache_hit_rate`, `cache_evictions`, `cache_entries` and `cache_memory_bytes` (the bytes those entries occupy). `cache_max_bytes` is the cache's own budget, which every model's entries share, and SHALL NOT be reported as a per-model allowance. `EMB.STATS` SHALL report the aggregate across all models. Both SHALL keep the field names, encodings and RESP array counts they have today, and a model whose cache is untouched SHALL report zeroes rather than another model's values.

#### Scenario: EMB.INFO shows cache stats

- **WHEN** a client sends `EMB.INFO minilm`
- **THEN** the response SHALL include `cache_hits`, `cache_misses`, `cache_hit_rate`, `cache_evictions`, `cache_entries` and `cache_memory_bytes` for `minilm`'s own entries, and `cache_max_bytes` as the budget they share

#### Scenario: Per-model counters are not the process's

- **GIVEN** two loaded models whose entries were looked up different numbers of times
- **WHEN** a client sends `EMB.INFO` for each
- **THEN** each reply SHALL carry its own model's hit and miss counts, and they SHALL differ from each other and from `EMB.STATS`' aggregate

#### Scenario: EMB.STATS includes cache totals

- **WHEN** a client sends `EMB.STATS`
- **THEN** the response SHALL include aggregate cache stats across all models

### Requirement: No cache when disabled

When cache is not configured, the server SHALL behave identically to today.

#### Scenario: Cache disabled, normal operation

- **WHEN** cache is not configured
- **THEN** all `EMB` and `EMB.MULTI` commands SHALL work without any cache overhead
- **THEN** `EMB.INFO` SHALL not include cache fields (or show zeros)

### Requirement: Cache invalidation preserves core LRU semantics
Administrative invalidation and snapshot capture SHALL use the existing `"txt:<model>:<sha256(text)>"` key identity and SHALL NOT change the observable hit, miss, insert, byte-budget, or least-recently-used eviction behavior of entries that remain in the cache.

#### Scenario: Scoped invalidation preserves remaining order
- **GIVEN** interleaved LRU entries for two models with known recency order
- **WHEN** all entries for one model are invalidated
- **THEN** the remaining model's relative recency order SHALL be unchanged
- **AND** its next insertion SHALL evict the same least-recent entry it would have evicted if the removed entries had never existed

### Requirement: Snapshot views preserve immutable published values
The cache SHALL permit a snapshot view to retain references to published embedding byte slices after releasing the cache mutex. Cache operations SHALL never mutate a published byte slice in place; replacement SHALL publish a new slice, and removal SHALL not invalidate an existing snapshot reference.

#### Scenario: Replace and evict during snapshot encoding
- **GIVEN** a snapshot view has captured an entry value
- **WHEN** the live cache replaces or evicts that key while encoding is gated
- **THEN** the snapshot view SHALL retain the originally captured bytes without a race
- **AND** the live cache SHALL contain the replacement or absence independently

### Requirement: Cache mutation generation
The cache SHALL maintain a monotonic mutation generation for successful inserts, replacements, evictions, resizes that evict, restores, and flushes. Reading or updating this generation SHALL reuse the cache's existing mutation critical section and SHALL NOT add synchronization to cache hits beyond the existing lock.

#### Scenario: Successful save records a clean generation
- **GIVEN** a snapshot captured cache generation N
- **WHEN** that snapshot completes successfully and no later mutation occurred
- **THEN** shutdown SHALL recognize the cache as clean and skip a redundant save
- **WHEN** a later mutation advances the generation
- **THEN** shutdown SHALL recognize the cache as dirty

### Requirement: Image embedding cache entries

The cache SHALL store image embeddings keyed by `img:<model>:<content-hash>`, where `<content-hash>` is derived from the source image bytes. Image entries SHALL participate in the same byte budget, LRU eviction, hit/miss/eviction statistics, snapshot capture, and mutation-generation accounting as text entries. Model-scoped invalidation (`EMB.CACHE.FLUSH <model>`) SHALL remove a model's image entries as well as its text entries, and SHALL NOT remove other models' image entries.

#### Scenario: Image entry is cached and hits

- **WHEN** the same image bytes are embedded twice for the same model
- **THEN** the second request is a cache hit under the same `img:<model>:<content-hash>` key

#### Scenario: Model-scoped flush removes image entries

- **WHEN** a client sends `EMB.CACHE.FLUSH <model>`
- **THEN** that model's image entries are removed and other models' entries are retained

#### Scenario: Image entries obey the byte budget

- **WHEN** image entries fill the cache byte budget
- **THEN** least-recently-used image and text entries are evicted under the same policy and counted as evictions

### Requirement: Cache stores owned copies of values

`Set` SHALL store an independent copy of the value bytes rather than a caller-owned slice. A stored entry SHALL NOT alias a shared backing buffer (such as a batch-wide embedding buffer whose per-row values are sub-slices), so retaining one small entry never pins a much larger buffer. The byte accounting reported by cache stats SHALL reflect the bytes the cache actually retains.

#### Scenario: Mutating the source does not change the cached value

- **WHEN** a value slice is stored with `Set` and the caller then mutates the same underlying array
- **THEN** a subsequent `Get` SHALL return the bytes as stored, not the mutated bytes

#### Scenario: A single cached row does not retain its batch

- **GIVEN** a batch inference that produced many rows in one backing buffer
- **WHEN** exactly one row is stored in the cache
- **THEN** the memory the cache retains SHALL be proportional to that row, not to the whole batch

### Requirement: Snapshots do not stall the hit path

Capturing a cache snapshot SHALL NOT block cache hits or evictions for the duration of a full traversal of the cache.

#### Scenario: Hits continue during a snapshot

- **WHEN** a snapshot is taken while clients are issuing cache hits
- **THEN** the hits SHALL succeed while the snapshot is being captured
- **AND** the snapshot SHALL contain a consistent view of the entries

#### Scenario: Concurrent hits do not wait for the traversal

- **WHEN** the cache holds its maximum entry count and a snapshot runs
- **THEN** concurrent hits SHALL NOT wait for the traversal to complete

### Requirement: Eviction always terminates

Eviction SHALL stop when no cache entry remains, so a byte-accounting discrepancy cannot turn a write into an infinite loop holding the cache's budget lock.

#### Scenario: Empty cache with exceeded accounting

- **WHEN** accounted bytes exceed the configured budget and every shard is empty
- **THEN** the next write SHALL complete
- **AND** the cache SHALL remain usable

### Requirement: Concurrent text misses share outstanding work
With reply caching enabled, overlapping eligible misses for identical text bytes on the same loaded model in one server SHALL share one outstanding inference row. Single-row misses are eligible; multiple missing rows are eligible only when the model passed batch determinism. Different keys SHALL progress independently. Coordination SHALL be bounded and SHALL NOT affect cache-disabled requests.

#### Scenario: Concurrent native and scripted requests
- **GIVEN** an outstanding cold `EMB` miss for a text
- **WHEN** an `EMB.MULTI` leg and a scripted `emb.embed` miss the same key before publication
- **THEN** all three SHALL receive the same successful embedding from one inferred row, respecting each reply format
- **AND** a later lookup SHALL hit the retained cache entry

#### Scenario: Multiple owners and duplicate positions
- **GIVEN** a batch-invariant model and concurrent commands containing `[A,B,A]` and `[B,A]`
- **WHEN** both commands miss and each initially owns a different key
- **THEN** both SHALL finish without deadlock, with one inference row per distinct key and the correct result at every position
- **AND** overflow positions truncated by the command limit SHALL remain null without participating in sharing

#### Scenario: Isolation and batch-sensitive results
- **WHEN** identical text is submitted to different models or distinct loaded versions of a model
- **THEN** each SHALL use its own result
- **WHEN** a failed or untested determinism probe leaves multiple rows to infer in one command
- **THEN** concurrent sharing SHALL NOT remove or reorder those rows

#### Scenario: Outstanding-key capacity reached
- **WHEN** all shared-work slots are occupied and another distinct key misses
- **THEN** that key SHALL use ordinary bounded admission without waiting for a sharing slot
- **AND** existing registered keys SHALL remain joinable and release their slots on completion

### Requirement: Independent caller lifetimes and error isolation
A caller awaiting shared work SHALL retain its own cancellation and admission deadline. Leaving a wait SHALL NOT cancel another caller's work. Failed work SHALL release waiters, SHALL NOT publish a cached error and SHALL permit a subsequent attempt. Inference already admitted SHALL retain its existing completion semantics.

#### Scenario: One waiting leg expires
- **WHEN** the waiting deadline of one `EMB.MULTI` leg expires while another caller owns its result
- **THEN** the expired leg SHALL be null without changing other successful slots or interrupting the owner
- **AND** an equivalent expired plain `EMB` wait SHALL use the existing admission error response

#### Scenario: Owner expires before admission
- **WHEN** the owner times out before admission while a follower still has time to run
- **THEN** the follower SHALL be able to obtain the result under its own remaining deadline rather than inherit the owner's timeout

#### Scenario: Inference failure or shutdown
- **WHEN** inference fails or shutdown closes admission
- **THEN** affected calls SHALL complete or receive the normal error without leaked waits or retained failed entries
- **AND** a valid independent caller SHALL NOT fail solely because an unrelated sibling input in another command failed

### Requirement: Shared response publication and accounting
Only successful fills SHALL publish cache entries, once per owned key. Sharing SHALL respect restored entries, ordinary flush ordering, eviction and cache byte limits. Logical request counts SHALL include waiters; a shared response SHALL NOT be reported as a cache hit, extra inference row or additional run merely because a caller waited.

#### Scenario: Restoration or publication wins the race
- **WHEN** a matching entry becomes available after a miss but before the caller takes ownership
- **THEN** the caller SHALL reuse the entry without submitting a redundant row

#### Scenario: Flush overlaps completion
- **WHEN** an owner inserts after a flush
- **THEN** the insertion SHALL be a normal post-flush entry
- **WHEN** a flush or eviction removes that entry before a follower consumes its result
- **THEN** the follower SHALL receive the completed value without reinserting it

#### Scenario: Successful result exceeds the cache budget
- **WHEN** a shared result is too large for the cache
- **THEN** current waiters SHALL receive it but a subsequent independent request SHALL miss

#### Scenario: Waiters do not inflate inference or cache hits
- **WHEN** eight simultaneous cold single-text requests join one successful computation before insertion
- **THEN** eight logical responses SHALL be accounted for, with one submitted row and no cache hits for those eight requests
