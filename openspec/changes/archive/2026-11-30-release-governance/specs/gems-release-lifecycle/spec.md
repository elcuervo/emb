# Spec Delta

## ADDED Requirements

### Requirement: Publication is idempotent and prerelease-aware

Re-running a release SHALL NOT fail on an already-published gem version, and a pre-release tag SHALL NOT overwrite the stable distribution channel.

#### Scenario: Rerun after partial publication

- **WHEN** the release workflow is re-run after a gem version was already pushed
- **THEN** the already-published version SHALL be skipped
- **AND** the job SHALL succeed

#### Scenario: Pre-release does not take the stable channel

- **WHEN** the tag is a pre-release
- **THEN** the Docker `latest` tag and the install script's default resolution SHALL continue to point at the newest stable release

### Requirement: Packaged launchers are exercised before publication

The release SHALL install the built `emb-server` gem and run its launcher before pushing it.

#### Scenario: Launcher starts the packaged binary

- **WHEN** the release builds the `emb-server` gem
- **THEN** it SHALL install the gem and run its launcher against a test model
- **AND** the launcher SHALL start the packaged binary successfully
