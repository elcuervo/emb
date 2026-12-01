# Spec Delta

## ADDED Requirements

### Requirement: Every close path waits for active work

Closing a server through any exported path SHALL wait for in-flight requests and background work before releasing resources, so no native session is closed under live inference.

#### Scenario: Close during a live request

- **WHEN** `Close` is called while a request is in flight
- **THEN** it SHALL wait for that request to finish before releasing sessions
- **AND** the request SHALL receive a normal reply or a shutdown error, not a crash

#### Scenario: Repeated close

- **WHEN** `Close` is called more than once
- **THEN** the second call SHALL return without double-releasing resources
