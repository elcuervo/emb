# Spec Delta

## ADDED Requirements

### Requirement: Per-change budgets are enforced by CI

The latency, memory, and throughput-scaling budgets SHALL be enforced by a required CI check, so a regression fails a pull request rather than only a manual run.

#### Scenario: Budget regression fails the pull request

- **WHEN** a change pushes a budgeted measurement beyond its tolerance
- **THEN** the required CI check SHALL fail
- **AND** it SHALL name the exceeded budget

#### Scenario: Unqualified host does not gate absolute numbers

- **WHEN** the check runs on a host that fails the validation host contract
- **THEN** absolute numbers SHALL NOT gate
- **AND** the check SHALL report the host as unqualified
