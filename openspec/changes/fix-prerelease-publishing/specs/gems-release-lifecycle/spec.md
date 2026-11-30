# Spec Delta

## MODIFIED Requirements

### Requirement: Publication is idempotent and prerelease-aware

Re-running a release SHALL NOT fail on an already-published gem version, and a pre-release tag SHALL NOT overwrite the stable distribution channel. The already-published check SHALL compare the exact version string, so a prerelease of a version does not count as that version being published.

#### Scenario: Rerun after partial publication

- **WHEN** the release workflow is re-run after a gem version was already pushed
- **THEN** the already-published version SHALL be skipped
- **AND** the job SHALL succeed

#### Scenario: Pre-release does not take the stable channel

- **WHEN** the tag is a pre-release
- **THEN** the Docker `latest` tag and the install script's default resolution SHALL continue to point at the newest stable release

#### Scenario: Published prerelease does not mask the stable version

- **WHEN** `0.5.0.pre1` is published and the workflow later runs for `0.5.0`
- **THEN** `0.5.0` SHALL be pushed
- **AND** the skip message SHALL NOT name `0.5.0` as already published
