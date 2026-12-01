# Spec Delta

## ADDED Requirements

### Requirement: Deployments are verified against the live service

A deployment SHALL be verifiable by probing the live service for the revision, version, and asset digests it is actually serving, and the verification SHALL fail when they differ from the repository.

#### Scenario: Stale deployment is detected

- **WHEN** the live site or bridge serves a version or preset digest different from the repository
- **THEN** the verification SHALL fail and name the stale surface

#### Scenario: Current deployment passes

- **WHEN** the live service matches the repository
- **THEN** the verification SHALL pass and record the deployed revision
