# Spec Delta

## ADDED Requirements

### Requirement: Eviction always terminates

Eviction SHALL stop when no cache entry remains, so a byte-accounting discrepancy cannot turn a write into an infinite loop holding the cache's budget lock.

#### Scenario: Empty cache with exceeded accounting

- **WHEN** accounted bytes exceed the configured budget and every shard is empty
- **THEN** the next write SHALL complete
- **AND** the cache SHALL remain usable
