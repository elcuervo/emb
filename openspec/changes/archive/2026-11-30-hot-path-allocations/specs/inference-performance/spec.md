# Spec Delta

## ADDED Requirements

### Requirement: Hot-path allocations are bounded

The served command path and the inference run path SHALL keep per-request allocations bounded by a tested budget, and a regression beyond that budget SHALL be detectable in CI.

#### Scenario: Repeated cache hits stay within budget

- **WHEN** the same command is served repeatedly from the cache
- **THEN** allocations per command SHALL stay within the recorded budget
- **AND** the budget test SHALL fail when the allocation count increases materially

#### Scenario: Admission stays within budget

- **WHEN** inference runs are admitted through the CPU gate
- **THEN** allocations per admitted run SHALL stay within the recorded budget
