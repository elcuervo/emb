# Spec Delta

## ADDED Requirements

### Requirement: The node view exposes saturation and host pressure
The sidekick SHALL show, per node, CPU admission waiters, timeouts and cumulative wait, the budget-enabled state, peak tokens and allowance source, and the host's throttled time and stolen time. Values an older node does not report SHALL be unavailable, never zero.

#### Scenario: The gate refuses work
- **WHEN** a node's admission waiters or timeouts rise
- **THEN** the node view shows queue depth and refusals distinctly from inference latency

#### Scenario: The host is the constraint
- **WHEN** throttled or stolen time is nonzero while the node carries work
- **THEN** the node view shows host contention rather than attributing the delay to the model

#### Scenario: Older node omits the plan
- **WHEN** the node reports no CPU plan or host-pressure counters
- **THEN** those fields read unavailable and no contention claim is shown

### Requirement: The node view exposes cache occupancy and truncation
The sidekick SHALL show cache bytes, the cache-restore limit and headroom, skipped restore entries, and counts of inputs dropped because a command exceeded the server's text, pair or image limit, with the window's increase. A rising dropped-input count SHALL be visible as such.

#### Scenario: Cache is near its restore limit
- **WHEN** restore headroom is nearly spent and entries were skipped
- **THEN** the node view shows the headroom and the skipped entries

#### Scenario: A command exceeds the server's limit
- **WHEN** inputs are dropped because a command exceeded the per-command text, pair or image limit
- **THEN** the node view shows the counts and their increase rather than only a healthy request rate

#### Scenario: No cache or dropped inputs reported
- **WHEN** the node reports neither cache restore data nor dropped-input counters
- **THEN** the view omits the block instead of showing zeros

### Requirement: Latency separates cache-served from executed work
The node view SHALL show the window's share of cache-served requests beside the p50, p95 and p99 and the count of requests that actually ran, and SHALL mark them unavailable when request attribution is missing.

#### Scenario: A warm cache masks the tail
- **WHEN** cache-served traffic dominates the window
- **THEN** the executed requests' percentiles and count are shown beside the server percentiles and the cached share

#### Scenario: No phase attribution
- **WHEN** the node reports no per-request attribution
- **THEN** the cached share and executed percentiles are unavailable, not derived from total latentcy

### Requirement: Model and event views expose per-run phases and batch shape
The model view SHALL show per-run dispatch, admission and run means and its cache entries and current/max bytes. The event view SHALL show the request's text count and measured preprocessing time where the node reports them.

#### Scenario: Busy model
- **WHEN** a model serves runs in the window
- **THEN** its per-run phase means and cache occupancy are shown alongside its rates

#### Scenario: Image request
- **WHEN** an attributed image event carries preprocessing time
- **THEN** the event shows that time as its own phase
