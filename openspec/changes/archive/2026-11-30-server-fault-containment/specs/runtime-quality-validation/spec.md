# Spec Delta

## ADDED Requirements

### Requirement: Fault containment is tested

Panic containment, close ordering, and concurrent script compilation SHALL each have a focused deterministic test.

#### Scenario: Panic containment test

- **WHEN** the fault-containment suite runs
- **THEN** it SHALL assert that a panicking handler does not terminate the server

#### Scenario: Close-ordering test

- **WHEN** the lifecycle suite runs
- **THEN** it SHALL assert that close waits for an in-flight request

#### Scenario: Concurrent compile test

- **WHEN** many unique scripts compile concurrently
- **THEN** every script SHALL compile successfully
- **AND** a repeated SHA SHALL be served from the cache
