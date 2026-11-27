# Spec Delta

## ADDED Requirements

### Requirement: The warm participates in shutdown

The boot warm SHALL be part of the shutdown drain. Shutdown SHALL NOT close model or script resources while a warm payload is executing; a warm loop still between payloads when shutdown begins SHALL stop. The warm SHALL still not gate readiness or startup.

#### Scenario: Shutdown during a warm payload

- **WHEN** a warm payload is inside inference and shutdown begins
- **THEN** the drain waits for that payload (within the shutdown timeout) before resources close

#### Scenario: Shutdown between warm payloads

- **WHEN** shutdown begins while the warm is between payloads
- **THEN** the warm stops and skips the remaining payloads without running them

#### Scenario: Readiness is unchanged

- **WHEN** the server reports ready
- **THEN** the warm may still be running, exactly as before
