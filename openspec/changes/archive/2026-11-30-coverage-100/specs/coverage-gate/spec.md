# Spec Delta

## MODIFIED Requirements

### Requirement: Coverage floor for production packages

The project SHALL enforce 100% cross-package statement coverage for every production package and for the production total, failing the gate when any production block is unexecuted. The only permitted exclusion is the process entrypoint (`main` function) of each package.

#### Scenario: Package below floor fails the gate

- **WHEN** a production package's cross-package coverage is below 100%
- **THEN** the coverage gate SHALL exit non-zero and name the package and its percentage

#### Scenario: Package at or above floor passes

- **WHEN** every production package and the production total are at 100%
- **THEN** the coverage gate SHALL exit zero

#### Scenario: Uncovered block fails the gate

- **WHEN** a production statement block is never executed and it is not a process entrypoint
- **THEN** the coverage gate SHALL fail, even when the package's percentage rounds to 100%

## ADDED Requirements

### Requirement: Coverage tests assert behavior

Every test added to reach an uncovered production block SHALL assert that block's observable behavior: its error value or message, state transition, bytes written, or decision taken. A test that only executes a function to mark it covered SHALL NOT be accepted as coverage.

#### Scenario: Error path asserted

- **WHEN** a previously uncovered error branch is tested
- **THEN** the test SHALL assert that the returned error identifies the condition
- **AND** the test SHALL fail if the error is replaced with a generic one

#### Scenario: Execute-only test rejected

- **WHEN** a coverage addition contains a test that asserts nothing about the block's output or effect
- **THEN** review SHALL reject it and the block SHALL remain uncovered

### Requirement: Untestable boundaries become helpers or process boundaries

Production logic that a single test run cannot execute SHALL be refactored into a pure helper the test can drive with explicit inputs, or reduced to the named process entrypoint. An internal logic path SHALL NOT receive a coverage exception.

#### Scenario: Platform branch covered on one host

- **WHEN** code selects behavior by operating system
- **THEN** the selection SHALL be callable with an explicit OS value
- **AND** each candidate branch SHALL have a test

#### Scenario: Startup failure path is testable

- **WHEN** startup can terminate the process on a configuration error
- **THEN** the decision SHALL be returned as an error by a testable function
- **AND** only the process entrypoint SHALL be excluded
