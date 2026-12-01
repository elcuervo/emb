# Spec Delta

## ADDED Requirements

### Requirement: A request panic does not stop the server

A panic raised while handling one request SHALL fail only that request, SHALL be recorded, and SHALL leave the server able to serve subsequent requests.

#### Scenario: Panicking command

- **WHEN** a command handler panics
- **THEN** the client SHALL receive an error reply or a closed connection
- **AND** a subsequent request on a new connection SHALL succeed

#### Scenario: Panic is observable

- **WHEN** a request panics
- **THEN** telemetry SHALL record the panic with the command and model context
