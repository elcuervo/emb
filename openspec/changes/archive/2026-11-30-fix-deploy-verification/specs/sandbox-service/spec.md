# Spec Delta

## ADDED Requirements

### Requirement: Read-only probes are bounded like every other upstream call

The status probe SHALL NOT queue behind the sandbox's single serialized upstream connection and SHALL NOT bypass the sandbox's per-client and global spend bounds. A probe issued while another command holds the connection SHALL return a bounded answer instead of waiting for that command's deadline.

#### Scenario: Probe during a busy upstream

- **WHEN** a status probe arrives while an exec command holds the upstream connection
- **THEN** the probe SHALL answer without waiting for the exec command to finish

#### Scenario: Flood of probes

- **WHEN** one client requests the status endpoint faster than the sandbox's per-client allowance
- **THEN** further probes SHALL be refused for the cooling period while other clients are served

#### Scenario: Upstream stall does not hold the probe

- **WHEN** the upstream stops answering
- **THEN** the probe SHALL return its error after a short bounded wait, not the command deadline
