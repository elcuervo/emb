# Spec Delta

## ADDED Requirements

### Requirement: The unauthenticated probe omits filesystem paths

The auth-exempt `INFO` reply SHALL NOT include absolute or relative filesystem paths such as `cache_snapshot_file` or `cache_restore_error`. An authenticated client SHALL continue to receive them.

#### Scenario: Pre-auth INFO hides paths

- **WHEN** a password is configured, a cache file is configured, and a client sends `INFO` without authenticating
- **THEN** the reply omits `cache_snapshot_file` and `cache_restore_error`

#### Scenario: Authenticated INFO keeps paths

- **WHEN** the client has authenticated
- **THEN** `INFO` reports the configured snapshot file and restore error as today
