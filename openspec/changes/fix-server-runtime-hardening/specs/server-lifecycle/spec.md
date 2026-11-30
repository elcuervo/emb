# Spec Delta

## ADDED Requirements

### Requirement: The bound address is readable without a race

The address a server is listening on SHALL be readable concurrently with startup, and after a `:0` bind it SHALL report the port the kernel assigned.

#### Scenario: Read after a goroutine start

- **WHEN** the server is started in a goroutine and its address is read
- **THEN** the read SHALL report the assigned port
- **AND** the race detector SHALL report no race
