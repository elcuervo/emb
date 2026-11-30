# Spec Delta

## ADDED Requirements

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
