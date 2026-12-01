# Spec Delta

## MODIFIED Requirements

### Requirement: A request panic does not stop the server

A panic raised while handling one request SHALL fail only that request, SHALL be recorded, and SHALL leave the server able to serve subsequent requests. Recorded means the panic is logged with the command name and counted where an operator can read it; admission and in-flight accounting SHALL be released whether or not the request had been admitted.

#### Scenario: Panicking command

- **WHEN** a command handler panics
- **THEN** the client SHALL receive an error reply or a closed connection
- **AND** a subsequent request on a new connection SHALL succeed

#### Scenario: Panic is observable

- **WHEN** a request panics
- **THEN** the panic SHALL be logged with the command name
- **AND** the count SHALL be readable from the server's `INFO` reply

#### Scenario: Panic after admission releases the accounting

- **WHEN** an admitted inference command panics
- **THEN** the admission permit and in-flight count SHALL be released
- **AND** the next admitted request SHALL succeed
