# Spec Delta

## ADDED Requirements

### Requirement: Published artifacts are smoke-tested

Every published release artifact SHALL be downloaded and executed after the release build, and the release SHALL fail if an artifact cannot start or reports a version other than the release tag.

#### Scenario: Tarball starts and reports its tag

- **WHEN** a release build publishes a tarball
- **THEN** the workflow SHALL extract it, run `emb -version`, and assert the reported version equals the tag

#### Scenario: A broken artifact fails the release

- **WHEN** an artifact fails to start or reports the wrong version
- **THEN** the release SHALL fail before the gem-publish jobs run

### Requirement: Release checksums are published and verified

Each release SHALL publish a checksum manifest covering every tarball, and the install script SHALL verify the downloaded tarball against it before extraction.

#### Scenario: Install verifies the download

- **WHEN** the install script downloads a tarball
- **THEN** it SHALL verify the tarball's checksum against the published manifest
- **AND** it SHALL abort without extracting on a mismatch

#### Scenario: Release without a manifest fails closed

- **WHEN** the resolved release has no checksum manifest
- **THEN** the install script SHALL fail with a clear error unless the user explicitly opts out of verification
