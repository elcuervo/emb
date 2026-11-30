# Spec Delta

## MODIFIED Requirements

### Requirement: Per-change budgets are enforced by CI

The required per-change CI check SHALL enforce the relative performance smoke gate, so a change that regresses inference behaviour fails a pull request rather than only a manual run. Absolute latency, memory, and throughput-scaling budgets SHALL be enforced on the reference tier, which runs only on a qualified host and never gates a pull request.

#### Scenario: Budget regression fails the pull request

- **WHEN** a change pushes a smoke-gate measurement beyond its relative tolerance
- **THEN** the required CI check SHALL fail
- **AND** it SHALL name the exceeded assertion

#### Scenario: Absolute budgets are recorded, not gated

- **WHEN** the reference-tier run executes the absolute budgets
- **THEN** it SHALL record their results
- **AND** it SHALL NOT block a pull request on an absolute number

#### Scenario: Unqualified host does not gate absolute numbers

- **WHEN** the check runs on a host that fails the validation host contract
- **THEN** absolute numbers SHALL NOT gate
- **AND** the check SHALL report the host as unqualified
