# Spec Delta

## ADDED Requirements

### Requirement: Lease acquisition honours the evaluation deadline

Waiting for a script session lease SHALL be bounded by the evaluation's deadline and cancellation, so a request cannot outlive its configured admission timeout while queued for a session.

#### Scenario: Deadline expires while waiting for a lease

- **WHEN** every script session is busy and the evaluation's deadline expires before a lease is granted
- **THEN** the request SHALL reply with an execution-time error
- **AND** no session SHALL be leased to that request

#### Scenario: Cancellation releases the waiter

- **WHEN** a client disconnects while its evaluation waits for a lease
- **THEN** the waiter SHALL leave the queue without acquiring a session
- **AND** the session pool's capacity SHALL remain correct
