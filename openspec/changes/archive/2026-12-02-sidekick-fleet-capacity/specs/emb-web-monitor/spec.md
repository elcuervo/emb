# Spec Delta

## ADDED Requirements

### Requirement: The fleet overview exposes headroom and saturation
The fleet overview SHALL show CPU-budget headroom as an aggregate, the minimum node, a uniform-low flag and the number of reporting nodes, with a five-minute series. It SHALL show saturation as active requests, admission waiters, admission timeouts and sessions busy/total. Headroom SHALL be labelled as CPU-budget headroom, not guaranteed throughput reserve.

#### Scenario: Every node is nearly out of budget
- **WHEN** all reporting nodes sit below the small-headroom threshold
- **THEN** the fleet overview states uniform low headroom and names the minimum node

#### Scenario: One node is constrained inside a healthy fleet
- **WHEN** the aggregate headroom looks healthy but one node is nearly out
- **THEN** that node's headroom is visible and not hidden by the average

#### Scenario: Queueing without high utilisation
- **WHEN** admission waiters or timeouts rise while CPU headroom remains
- **THEN** the fleet overview shows saturation as the binding signal

### Requirement: The fleet overview exposes load skew and membership loss
The fleet overview SHALL show each node's request share, an imbalance ratio against its peers, the busiest node, and a five-minute skew series once the fleet has settled. It SHALL distinguish unreachable, stale and orphaned members.

#### Scenario: Sustained imbalance
- **WHEN** one node carries well above its peers' mean for the window
- **THEN** the overview names the busiest node and shows the ratio over time, separate from adding capacity

#### Scenario: Capacity is lost to reachability
- **WHEN** nodes are unreachable or stale
- **THEN** they are counted as lost capacity, distinct from an orphaned node that still answers

### Requirement: Fleet rows carry per-node diagnosis
The fleet membership view SHALL show each reachable node's p95 latency, CPU, cache hit ratio, error rate, reason and full health signal list, keeping the drill-down to its detail.

#### Scenario: Degraded node in the fleet
- **WHEN** a node is degraded
- **THEN** its row states the driving reason and signals without opening the node

#### Scenario: Peer comparison
- **WHEN** several nodes serve traffic
- **THEN** their latency, CPU, cache and error values are comparable in the rows

#### Scenario: Idle node
- **WHEN** a reachable node serves no traffic
- **THEN** its row says idle and is not presented as faulty

### Requirement: Fleet advice is accompanied by structured bindings
The fleet overview SHALL expose binding-resource counts and the first node's identity, action, dominant phase and share beside the existing advice sentence, without repeating that sentence's prose.

#### Scenario: Several nodes bind on the same resource
- **WHEN** more than one node binds on CPU
- **THEN** the overview shows the count and the node to inspect first

#### Scenario: Quiet fleet
- **WHEN** no node binds and none stands out
- **THEN** no binding entries and no first node are shown
