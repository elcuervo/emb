# Spec Delta

## ADDED Requirements

### Requirement: A lazy load and registry close do not overlap

A background lazy load SHALL hold the registry open while it runs, and a load that has not begun when shutdown closes the registry SHALL open no sessions. `Registry.Close` SHALL NOT destroy native resources while a load started by a request is still opening sessions.

#### Scenario: Load and shutdown overlap

- **WHEN** the first request for a lazy model starts the background load and a shutdown begins immediately after
- **THEN** the load completes before resources close, or observes the closed registry and opens nothing

#### Scenario: Closed registry starts no load

- **WHEN** the registry is closed before the load goroutine acquires its read lock
- **THEN** the goroutine returns without creating a session or touching the ORT environment
