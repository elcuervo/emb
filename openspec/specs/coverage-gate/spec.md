# coverage-gate Specification

## Purpose
Defines the coverage bar for emb's production packages and requires it to be measured honestly, enforced in CI, and validated by the project's performance tests and system tests.

## Requirements

### Requirement: Cross-package coverage measurement

The project SHALL measure test coverage with cross-package instrumentation so a package exercised only through another package's tests is credited, and SHALL report the total together with the documented exclusions.

#### Scenario: Coverage target measures cross-package

- **WHEN** the coverage target is run
- **THEN** it SHALL use cross-package instrumentation (`-coverpkg=./...`) and report the merged total
- **AND** a package exercised through a sibling package's tests SHALL be credited in that total

#### Scenario: Exclusions are documented

- **WHEN** the coverage total is reported
- **THEN** the command-line entrypoints and the benchmark harness SHALL be named as exclusions and excluded from the production total
- **AND** the production total SHALL be reported separately from the whole-repository total

### Requirement: Coverage floor for production packages

The project SHALL enforce 100% cross-package statement coverage for every production package and for the production total, failing the gate when any production block is unexecuted. The exclusions SHALL be the documented ones: the `main` entrypoint of each package, the command packages under `cmd/`, and the benchmark harnesses under `bench/`. The production total SHALL be reported using exactly those exclusions.

#### Scenario: Package below floor fails the gate

- **WHEN** a production package's cross-package coverage is below 100%
- **THEN** the coverage gate SHALL exit non-zero and name the package and its percentage

#### Scenario: Package at or above floor passes

- **WHEN** every production package and the production total are at 100%
- **THEN** the coverage gate SHALL exit zero

#### Scenario: Uncovered block fails the gate

- **WHEN** a production statement block is never executed and it is not a process entrypoint
- **THEN** the coverage gate SHALL fail, even when the package's percentage rounds to 100%

#### Scenario: Exclusions match the gate

- **WHEN** the production total is reported
- **THEN** the excluded packages SHALL be exactly those the gate skips
- **AND** the exclusion list itself SHALL be checked, not assumed

### Requirement: CI executes the CGo-dependent suites

Continuous integration SHALL execute the CGo-dependent package tests on pull requests, with the ONNX runtime and the model fixture available, so measured coverage is enforced rather than local-only. The same packages SHALL additionally be executed under Go's race detector in the same job and on the same pull request, so a data race in the served path fails the build. A test whose fixture work is bounded by a wall-clock deadline SHALL take the server's test-only deadline seam rather than relying on the machine being fast enough for an instrumented build.

#### Scenario: CGo suites run on a pull request

- **WHEN** a pull request changes Go code in the CGo-dependent packages
- **THEN** CI SHALL run the tests for the server, registry, pipeline, ONNX, script, image-processing, and emb-top packages
- **AND** a failing test in any of them SHALL fail the job

#### Scenario: The race detector covers the served path

- **WHEN** the CGo test job runs
- **THEN** the server, registry, pipeline, ONNX, script and admission packages SHALL also run with the race detector enabled
- **AND** a reported data race SHALL fail the job

#### Scenario: Fixture is available to CI

- **WHEN** the CGo test job runs
- **THEN** the ONNX runtime and the model fixture the tests require SHALL be present, so model-dependent tests execute rather than skip

### Requirement: Skipped tests are accounted for

The test run SHALL report the number of skipped or fixture-gated tests, so a passing run is distinguishable from a run in which the model-dependent tests did not execute.

#### Scenario: Absent fixture is reported

- **WHEN** a model- or fixture-dependent test is skipped because its fixture is absent
- **THEN** the run SHALL report the skip count (or a summary naming the skipped tests)
- **AND** the job SHALL NOT present the run as fully executed

### Requirement: Coverage work is validated by performance tests

The coverage additions SHALL be validated by the project's performance harnesses: the benchmark baseline SHALL remain within the documented noise gate, and the test suite's wall-clock SHALL remain within its recorded budget.

#### Scenario: Benchmark baseline unchanged

- **WHEN** the performance harness runs against the build carrying the new tests and compares to the recorded baseline
- **THEN** every cell SHALL remain within the documented noise tolerance (req/s within the configured bound, p50 within the configured bound)

#### Scenario: Suite wall-clock bounded

- **WHEN** the full test suite runs
- **THEN** its wall-clock SHALL remain within the recorded budget for the suite, and the new tests SHALL NOT require a network download or a live model beyond the existing fixture

### Requirement: Coverage work is validated by system tests

The coverage additions SHALL be accepted only when the project's system tests pass against a running server.

#### Scenario: System test suite passes

- **WHEN** the coverage change is validated
- **THEN** the end-to-end suite (Go server tests plus the Ruby client suite via the unified runner) SHALL pass
- **AND** the embedding reference checks and the multi-model byte-equality check SHALL pass
- **AND** both gems SHALL build and validate

#### Scenario: No production behavior change

- **WHEN** the coverage change is validated
- **THEN** the existing system tests SHALL pass unmodified, and no wire-format or configuration behavior SHALL change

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

### Requirement: Skipped suites are not a pass

A CI run SHALL NOT report success when a fixture-dependent suite was skipped, unless the skip is covered by an explicit, reviewed allowlist entry that matches the package and test name exactly.

#### Scenario: Missing fixture fails the gate

- **WHEN** a fixture-dependent test skips and no allowlist entry matches its package and test name exactly
- **THEN** the CI job SHALL fail
- **AND** it SHALL name the skipped test and the fixture the allowlist documents

#### Scenario: Allowlisted skip is reported

- **WHEN** a skip matches the reviewed allowlist
- **THEN** the job SHALL report it without failing
- **AND** the allowlist entry SHALL be visible in the job log

#### Scenario: A lookalike name is not allowlisted

- **WHEN** a skip's package and test name are a prefix of an allowlisted entry
- **THEN** the gate SHALL treat it as unexpected and fail

#### Scenario: A package-level skip is not allowlisted by accident

- **WHEN** a skip names a package but no test
- **THEN** the gate SHALL fail unless an entry names that package with an empty test field
