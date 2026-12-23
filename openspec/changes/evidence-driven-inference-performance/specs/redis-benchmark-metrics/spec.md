# Spec Delta

## ADDED Requirements

### Requirement: Twin-model measurements preserve workload identity
A measurement labelled cold twin inference SHALL send one `EMB.MULTI` command per sample with the same text bytes for both models, fresh across measured commands. A warm twin measurement SHALL use prepopulated entries for both models. The recipe SHALL distinguish these from a fixed-input, cache-disabled control.

#### Scenario: Cold twins exercise both models
- **WHEN** the cold recipe sends multiple commands to two ready models
- **THEN** the two payloads in each command SHALL match each other and differ from every earlier measured command in the pass
- **AND** both slots SHALL return valid embeddings without a cache hit

#### Scenario: Cache hits are intentional
- **WHEN** a warmed twin pass begins
- **THEN** both legs SHALL be served from cache throughout measurement and neither model's inference run counter SHALL advance

#### Scenario: Unexpected work is not published as a success
- **WHEN** the driver fails, either slot is null or erroneous, or observed cache behavior contradicts the workload label
- **THEN** the recipe SHALL identify the invalid cell and SHALL NOT report its throughput as a successful measurement for that workload

#### Scenario: Unsupported historical comparison
- **WHEN** a published twin result came from a recipe with repeated input and caching enabled, without proof of misses
- **THEN** the documentation SHALL NOT present it as an uncached inference baseline or speedup
