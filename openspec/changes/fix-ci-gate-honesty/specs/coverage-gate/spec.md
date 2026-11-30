# Spec Delta

## MODIFIED Requirements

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
