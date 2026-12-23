# Spec Delta

## ADDED Requirements

### Requirement: Workload labels describe measured input diversity
The Fargate matrix SHALL send distinct payloads within each `unique-text` repetition with caching disabled, including under pipelining. It SHALL keep fixed-length and warmed cache-hit controls separate. A cell that cannot demonstrate its specified workload SHALL NOT count as a completed measurement.

#### Scenario: Concurrent and pipelined clients
- **WHEN** multiple clients submit a unique-text cell with pipeline depth greater than one
- **THEN** the observed text count and distinct text count SHALL both equal the requested command count across all clients, including a final partial pipeline
- **AND** no unexpanded randomization marker SHALL reach the model

#### Scenario: Fixed controls stay fixed
- **WHEN** the matrix measures fixed-length and cache-hit cells
- **THEN** each SHALL repeat the designated text, with caching disabled for the former and the latter warmed before timing

### Requirement: Workload methodology is part of comparison identity
The recorded bundle SHALL identify the input generation method for unique-text cells. The diff SHALL refuse to compare corrected cells with cells whose method is missing or incompatible, even on matching hosts.

#### Scenario: Old result has a matching host
- **WHEN** the candidate uses distinct inputs but the baseline lacks the corrected workload identity
- **THEN** the diff SHALL report the incompatibility and require a new baseline rather than issue a performance verdict

#### Scenario: Like-for-like comparison
- **WHEN** the host fingerprints, workload methods and cell dimensions match
- **THEN** the existing per-cell tolerance checks SHALL continue to apply
