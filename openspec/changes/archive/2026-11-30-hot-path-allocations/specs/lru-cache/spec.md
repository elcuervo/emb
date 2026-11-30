# Spec Delta

## ADDED Requirements

### Requirement: Snapshots do not stall the hit path

Capturing a cache snapshot SHALL NOT block cache hits or evictions for the duration of a full traversal of the cache.

#### Scenario: Hits continue during a snapshot

- **WHEN** a snapshot is taken while clients are issuing cache hits
- **THEN** the hits SHALL succeed while the snapshot is being captured
- **AND** the snapshot SHALL contain a consistent view of the entries

#### Scenario: Concurrent hits do not wait for the traversal

- **WHEN** the cache holds its maximum entry count and a snapshot runs
- **THEN** concurrent hits SHALL NOT wait for the traversal to complete
