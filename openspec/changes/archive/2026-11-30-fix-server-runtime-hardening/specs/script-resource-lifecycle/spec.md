# Spec Delta

## ADDED Requirements

### Requirement: A failed compile never wedges a later one

A single-flight create that panics SHALL remove its in-flight record and release every waiting caller with an error, and a later request for the same key SHALL retry the create instead of waiting on a record that will never be completed.

#### Scenario: Panic during compile releases waiters

- **WHEN** the create function for a key panics while another caller waits on it
- **THEN** the waiting caller SHALL receive an error
- **AND** the in-flight record SHALL be removed

#### Scenario: The next request retries

- **WHEN** the same key is requested after a panicking create
- **THEN** the create SHALL run again
- **AND** a successful result SHALL be stored
