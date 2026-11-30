# Spec Delta

## ADDED Requirements

### Requirement: The bridge reports what it is running

The sandbox bridge SHALL expose the server version and the preset digests it is serving, so an operator can compare the live service with the repository without inspecting logs.

#### Scenario: Version and digests are readable

- **WHEN** an operator probes the bridge's status surface
- **THEN** the reply SHALL name the running server version and each preset's digest

#### Scenario: Probe needs no privileged access

- **WHEN** a read-only client probes the status surface
- **THEN** it SHALL receive the version and digests without privileged credentials
