# Spec Delta

## ADDED Requirements

### Requirement: The node view identifies its node context
In a fleet with more than one node, opening a node SHALL present a distinct node context: a sticky panel with a labelled orange `NODE VIEW` header carrying `NODE n OF m`, the node name, health, request share, p95 latency and sample freshness, and a control that returns to the fleet overview. The header label SHALL carry the mode so colour is not the only cue, and the context SHALL NOT appear when only one node is configured.

#### Scenario: Opening a node from the fleet
- **WHEN** an operator selects a node in a multi-node fleet
- **THEN** the node view shows the orange `NODE VIEW` header with `NODE n OF m`, the sticky identity panel, and the fleet return control

#### Scenario: Returning to the fleet
- **WHEN** an operator uses the fleet return control on a node view
- **THEN** the fleet overview opens

#### Scenario: Single-node configuration
- **WHEN** exactly one node is configured
- **THEN** no breadcrumb, `NODE n OF m` marker, orange mode header, or fleet return control is shown

#### Scenario: Context is not colour-only
- **WHEN** a reader cannot distinguish the colours
- **THEN** the header, identity panel and breadcrumb still state the node name, health and position in words

### Requirement: The node view exposes the complete health signal list
The node view SHALL show every health signal the node reports, not only the first reason, and SHALL state when no signal is reported.

#### Scenario: Several signals
- **WHEN** a node reports more than one health signal
- **THEN** the node view lists each signal's text and distinguishes it from the node's state

#### Scenario: No signals
- **WHEN** a node reports no health signal
- **THEN** the node view says that no signal was reported rather than showing an empty block

### Requirement: The node view visualises node health against the fleet
The node view SHALL draw the node's p50/p95/p99 latency band and, when reported, the executed-request counterparts; comparison bars for request share, p95, CPU and cache against the fleet; CPU-budget headroom and admission queue meters; cache occupancy relative to the restore limit; and error-rate and session series from retained history. A measurement the node does not report SHALL read unavailable.

#### Scenario: Busy node
- **WHEN** a node serves requests with reported percentiles
- **THEN** the latency band shows p50, p95 and p99 and separates cache-served percentiles from executed-request percentiles

#### Scenario: Queue is the constraint
- **WHEN** a node reports admission waiters or timeouts
- **THEN** the queue meters show them distinctly from inference latency

#### Scenario: Cache approaches its restore limit
- **WHEN** a node reports cache occupancy and a restore limit
- **THEN** the view shows occupancy against that limit and any reported headroom

#### Scenario: Missing measurement
- **WHEN** a node omits a percentile, phase, session or cache measurement
- **THEN** that visual reads unavailable and is not drawn as zero

### Requirement: The fleet overview summarises cluster health
The fleet overview SHALL show a health composition of its members with healthy, degraded, critical and no-data counts and the number reporting; one health summary per node carrying its health, request history, p95, CPU, cache, errors and sample age, which opens that node; and a p95-by-node comparison against the fleet p95. These values SHALL come from the same snapshot rows as the membership table.

#### Scenario: Mixed health
- **WHEN** the fleet contains healthy, degraded, critical and unreachable members
- **THEN** the composition counts match the membership rows and name each condition

#### Scenario: A node opens from its health summary
- **WHEN** an operator selects a node's health summary
- **THEN** that node's view opens, with the same result as selecting its membership row

#### Scenario: History is unavailable
- **WHEN** a node has fewer than two measured request samples
- **THEN** its health summary says the history is unavailable instead of drawing a flat line

#### Scenario: Values agree with the table
- **WHEN** a node's p95, CPU, cache or error value is compared between its health summary and its membership row
- **THEN** both show the same snapshot value

### Requirement: Fleet history charts carry the cluster pressure signals
The fleet overview SHALL draw error rate, in-flight requests, admission waiters and sessions busy/total from the retained fleet history, and SHALL draw a request-share history that shows the busiest nodes plus an explicit remainder. Missing points SHALL be gaps or read unavailable, never zero.

#### Scenario: Queueing without a latency spike
- **WHEN** admission waiters rise while fleet p95 stays flat
- **THEN** the admission-waiter series makes the pressure visible

#### Scenario: Series not reported
- **WHEN** the fleet history carries no value for a series in the window
- **THEN** that chart reads unavailable or is omitted rather than drawing zero

#### Scenario: Share history is bounded
- **WHEN** the fleet has more nodes than the share chart draws individually
- **THEN** the busiest nodes are drawn and the remaining share is labelled as a remainder

### Requirement: Health visuals remain accessible and bounded
Health visuals SHALL provide text alternatives and SHALL NOT rely on colour alone; SHALL remain complete under reduced motion; SHALL remain usable at the maximum supported fleet size with the retained history; and SHALL adapt without horizontal scrolling on a narrow viewport.

#### Scenario: Screen reader summary
- **WHEN** a health visual is read by assistive technology
- **THEN** its accessible name states the counts, values and what colour or size encodes

#### Scenario: Reduced motion
- **WHEN** the browser requests reduced motion
- **THEN** every health visual is complete without animation

#### Scenario: Maximum fleet
- **WHEN** the monitor retains the maximum supported number of nodes
- **THEN** the overview remains readable and no health visual requires per-point interaction

#### Scenario: Narrow viewport
- **WHEN** the monitor is opened on a narrow viewport
- **THEN** the context strip, health summaries and charts wrap without horizontal scrolling

## MODIFIED Requirements

### Requirement: Colour and shape carry one meaning across the dashboard
Health and priority colours SHALL mean the same thing in the graph, the load distribution, the membership badges and the action block: paper is healthy, amber is degraded, orange is critical or the first node to inspect, and grey or dashed is lost or unavailable. The node view's mode header MAY use the signal orange, but only as a labelled band naming the node view and member position, never as a health mark. A legend SHALL state the health mapping, and no status SHALL rely on colour alone.

#### Scenario: The legend matches the marks
- **WHEN** the graph and membership badges are compared
- **THEN** a healthy node is paper in both, a degraded node is amber, a critical node is orange, and a lost node is grey or dashed

#### Scenario: The first node is a ring, not a fill
- **WHEN** the first node to inspect is also healthy
- **THEN** its fill stays the healthy paper and an orange ring and lane mark it as the first node, so its health is not overwritten

#### Scenario: Status is not colour-only
- **WHEN** a reader cannot distinguish the colours
- **THEN** the node label, the membership badge text and the accessible names still state health and the first node

#### Scenario: The node-mode header is labelled
- **WHEN** a node view opens in a fleet
- **THEN** its orange header states `NODE VIEW` and the member position, so the mode is not conveyed by colour alone
