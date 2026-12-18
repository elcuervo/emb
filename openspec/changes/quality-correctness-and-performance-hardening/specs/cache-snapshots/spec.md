# Spec Delta

## ADDED Requirements

### Requirement: Saved generation never exceeds captured mutations
A successful snapshot SHALL mark only cache mutations that its captured entries could include as saved. Writes concurrent with capture SHALL leave the cache dirty whenever they were not captured, so a later periodic or shutdown save can persist them. Taking an extra snapshot when a write was captured but its generation remains newer is acceptable.

#### Scenario: Write to an already-captured shard
- **GIVEN** a save has captured one cache shard but has not finished capturing other shards
- **WHEN** a request adds an entry to the first shard
- **THEN** that entry SHALL NOT be treated as persisted by the running save
- **AND** the next eligible automatic save SHALL capture it

#### Scenario: Clean snapshot still skips redundant work
- **WHEN** a snapshot completes and no mutation follows its captured generation
- **THEN** a later periodic tick SHALL skip the redundant save

## MODIFIED Requirements

### Requirement: Bounded shutdown snapshot
After inference requests drain, graceful shutdown SHALL request a final save only when persistence is configured, `cache_save_on_shutdown=true`, and the cache mutation generation differs from the last successful snapshot. It SHALL wait only within the remaining shutdown context, reuse an already-active save if that save covers the drained cache, and start a final save if the cache remains dirty after the active save completes. It SHALL terminate even when saving fails or times out.

#### Scenario: Dirty cache saved on graceful shutdown
- **GIVEN** a dirty persistent cache and sufficient shutdown time
- **WHEN** SIGINT or SIGTERM initiates graceful shutdown
- **THEN** active inference SHALL drain first
- **AND** one final atomic snapshot SHALL complete before resources close

#### Scenario: Clean cache skips redundant save
- **GIVEN** no cache mutation since the last successful save
- **WHEN** graceful shutdown begins
- **THEN** no new snapshot SHALL be written

#### Scenario: Shutdown save explicitly disabled
- **GIVEN** a dirty persistent cache and `cache_save_on_shutdown=false`
- **WHEN** graceful shutdown begins
- **THEN** no final save SHALL start
- **AND** shutdown SHALL otherwise follow the normal drain and resource-close sequence

#### Scenario: Shutdown deadline expires
- **GIVEN** a snapshot is blocked beyond the shutdown deadline
- **WHEN** the deadline expires
- **THEN** shutdown SHALL continue and terminate
- **AND** the last complete snapshot SHALL remain valid

#### Scenario: Earlier save overlaps final requests
- **GIVEN** a periodic save captures the cache while admitted requests are still running
- **WHEN** those requests mutate the cache and then drain before shutdown's deadline
- **THEN** shutdown SHALL wait for that save and persist the remaining dirty generation before closing resources

#### Scenario: Overlapping save already covers drained cache
- **GIVEN** an active save captured all mutations before requests drained
- **WHEN** the save completes during graceful shutdown
- **THEN** shutdown SHALL NOT write a redundant snapshot
