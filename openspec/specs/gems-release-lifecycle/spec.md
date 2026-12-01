# gems-release-lifecycle

## Purpose

Specifies the release lifecycle requirements for both Ruby gems, including gem testing and publication during the release workflow.

## Requirements

### Requirement: Gem testing in release pipeline

The release workflow SHALL test both gems before publishing.

#### Scenario: Gems tested with running server

- **WHEN** the release workflow runs
- **THEN** a `test-gems` job SHALL start after all `build-*` jobs complete
- **THEN** it SHALL download the `emb` binary from the release artifacts
- **THEN** it SHALL start the `emb` server with a test configuration
- **THEN** it SHALL run `cd gems/emb && bundle exec rake` (RSpec suite)
- **THEN** it SHALL build `gems/emb-server` gem to validate it
- **THEN** it SHALL stop the server
- **THEN** the exit code SHALL be 0

### Requirement: Both gems published on release

The release workflow SHALL publish both `gems/emb` (Ruby client) and `gems/emb-server` (distribution) to rubygems.org.

#### Scenario: emb gem published

- **WHEN** the release workflow runs
- **THEN** `gems/emb` SHALL be built as a platform-independent `ruby` gem
- **THEN** it SHALL be pushed to rubygems.org

#### Scenario: emb-server gems published per platform

- **WHEN** the release workflow runs
- **THEN** `gems/emb-server` SHALL be built for each supported platform (`arm64-darwin`, `x86_64-linux`, `aarch64-linux`)
- **THEN** each platform variant SHALL be pushed to rubygems.org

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

### Requirement: Packaged launchers are exercised before publication

The release SHALL install the built `emb-server` gem and run its launcher before pushing it.

#### Scenario: Launcher starts the packaged binary

- **WHEN** the release builds the `emb-server` gem
- **THEN** it SHALL install the gem and run its launcher against a test model
- **AND** the launcher SHALL start the packaged binary successfully
