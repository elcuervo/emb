# runtime-quality-validation Specification

## Purpose
Specifies the regression and static-quality bar for the runtime lifecycle boundaries: admission, drain, pool construction and closure, batch bounds, and download publication are covered by focused deterministic tests, and the existing vet and dead-code checks keep passing.

## Requirements

### Requirement: Runtime quality checks
The repaired runtime boundaries SHALL have focused regression tests, and the repository SHALL pass its existing full vet and dead-code checks without expanding CI infrastructure.

#### Scenario: Runtime lifecycle regression

- **WHEN** pool construction, closure, concurrent model initialization, request admission, shutdown, batch bounds, or download publication regresses
- **THEN** a focused deterministic test SHALL fail

#### Scenario: Static quality regression

- **WHEN** the completed implementation is validated
- **THEN** `go vet ./...` and `just deadcode` SHALL both pass inside `nix develop`

### Requirement: Model auto-configuration regression tests

The model-loading boundary SHALL have focused tests proving that a model configured without explicit dimension, maximum length, output tensor, or pooling mode is configured from its graph and `config.json`, with a defined fallback when detection fails.

#### Scenario: Detection is exercised

- **WHEN** a model is loaded with `Dim`, `MaxLength`, `OutputTensor`, and `Pooling` left unset
- **THEN** a test SHALL cover detection of the dimension, maximum length, output tensor, and pooling mode from the model's metadata

#### Scenario: Detection fallback is exercised

- **WHEN** the model's metadata cannot supply a value (missing or unparseable `config.json`, no rank-2/rank-3 output)
- **THEN** a test SHALL cover the documented fallback value rather than a silent zero

### Requirement: Cached script reply encoding regression tests

The bytes stored for and replayed from the script reply cache SHALL be tested for every reply shape the server can cache, including null and error replies, not only the shapes the live-connection writer handles.

#### Scenario: Null and error encodings are covered

- **WHEN** a script result is a null value or an error table
- **THEN** a test SHALL assert the encoded cache bytes for that result
- **AND** the encoded bytes SHALL match what the live connection writes for the same result

### Requirement: Image resource construction regression tests

Image session pool construction SHALL have focused tests that do not require a real vision export: successful open, closure, and rollback when a later session fails to construct.

#### Scenario: Image pool lifecycle is covered

- **WHEN** an image session pool is constructed
- **THEN** a test SHALL cover successful construction, that every opened session is closed exactly once, and that sessions opened before an injected construction failure are rolled back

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

### Requirement: The suite is green on a clean checkout

Fixture-dependent tests SHALL skip with the standard install hint when their fixture is absent, so `go test ./...` passes on a clean checkout rather than failing on a missing file.

#### Scenario: Clean checkout without fixtures

- **WHEN** the test suite runs without any downloaded model
- **THEN** fixture-dependent tests SHALL skip with a message naming the fixture
- **AND** the suite SHALL exit successfully

#### Scenario: Provisioned checkout executes them

- **WHEN** the fixture is present
- **THEN** the same tests SHALL execute rather than skip

### Requirement: Race coverage spans the served and command paths

The race detector SHALL run over every package that starts goroutines or serves requests, and any excluded package SHALL be documented with its reason.

#### Scenario: Race job covers the command packages

- **WHEN** the race check runs
- **THEN** it SHALL include the server, registry, pipeline, ONNX, script, permit, dashboard, stress, telemetry, and command packages
- **AND** a race in any of them SHALL fail the check
