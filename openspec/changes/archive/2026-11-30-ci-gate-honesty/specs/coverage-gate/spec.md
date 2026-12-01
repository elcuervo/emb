# Spec Delta

## ADDED Requirements

### Requirement: Skipped suites are not a pass

A CI run SHALL NOT report success when a fixture-dependent suite was skipped, unless the skip is covered by an explicit, reviewed allowlist.

#### Scenario: Missing fixture fails the gate

- **WHEN** a fixture-dependent test skips because its model is absent
- **THEN** the CI job SHALL fail
- **AND** it SHALL name the skipped tests and the fixture to install

#### Scenario: Allowlisted skip is reported

- **WHEN** a skip matches the reviewed allowlist
- **THEN** the job SHALL report it without failing
- **AND** the allowlist entry SHALL be visible in the job log
