# Spec Delta

## MODIFIED Requirements

### Requirement: Published artifacts are smoke-tested

Every published release artifact SHALL be downloaded and executed after the release build, and the release SHALL fail if an artifact cannot start or reports a version other than the release tag. Verification SHALL complete before any gem-publish job starts, so a broken artifact never ships beside a published gem.

#### Scenario: Tarball starts and reports its tag

- **WHEN** a release build publishes a tarball
- **THEN** the workflow SHALL extract it, run `emb -version`, and assert the reported version equals the tag

#### Scenario: A broken artifact fails the release

- **WHEN** an artifact fails to start or reports the wrong version
- **THEN** the release SHALL fail before the gem-publish jobs run

#### Scenario: Verification gates gem publication

- **WHEN** artifact verification fails while the image build succeeds
- **THEN** neither gem-publish job SHALL start
