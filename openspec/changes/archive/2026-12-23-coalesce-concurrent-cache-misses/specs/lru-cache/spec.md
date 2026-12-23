# Spec Delta

## ADDED Requirements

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
