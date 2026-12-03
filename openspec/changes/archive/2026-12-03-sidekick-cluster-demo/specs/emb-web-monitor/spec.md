# Spec Delta

## ADDED Requirements

### Requirement: The sidekick serves a labelled synthetic fleet demo
The sidekick SHALL serve a demo page that renders its fleet overview and node drill-down from measurements generated in the browser. The page SHALL identify itself as a demo in its title, a persistent visible band, its connection status, and its footer, and SHALL issue no request to a monitored node or to the monitor's own data endpoints.

#### Scenario: Demo opens on the fleet overview
- **WHEN** a viewer opens the demo URL
- **THEN** the fleet overview renders a multi-node fleet with throughput, latency, capacity, membership and five minutes of history, and a demo label is visible without scrolling

#### Scenario: Demo drills into a node
- **WHEN** the viewer selects a node in the demo membership ledger
- **THEN** that node's dashboard renders from the same synthetic data, with a way back to the fleet

#### Scenario: Demo makes no upstream request
- **WHEN** the demo page loads and runs
- **THEN** it requests neither the monitor's snapshot or stream endpoint nor any EMB node, and its figures come only from scripts served by the monitor

#### Scenario: Demo keeps the monitor's retention bounds
- **WHEN** the demo shows history or events
- **THEN** it keeps five minutes of one-second samples, the newest 128 events per node, and the newest eight events in the table, matching the live monitor rather than advertising more

### Requirement: Synthetic data never reads as live measurement
The live monitor SHALL never load demo data, and the demo SHALL NOT describe its figures as live, measured from an EMB node, or current production traffic. The demo's status and chart summaries SHALL name the data simulated, and the page SHALL be marked noindex.

#### Scenario: Live dashboard stays live
- **WHEN** the monitor's root page is opened
- **THEN** it reads only node snapshots and never loads the demo data source

#### Scenario: Status names the simulation
- **WHEN** the demo is updating
- **THEN** its connection status reads as a demo or simulation rather than "Live measurements"

#### Scenario: Summaries do not claim measurement
- **WHEN** a demo chart summary or event list describes its samples
- **THEN** it says the samples are simulated and does not attribute them to a node, a run, or a benchmark

#### Scenario: Demo stays out of search
- **WHEN** the demo page is fetched
- **THEN** its markup marks it noindex and nofollow

### Requirement: Demo content is deterministic and self-consistent
The demo generator SHALL produce a fixed seed on each load, with fleet totals equal to the sum of its nodes and node shares that sum to the fleet total. The demo SHALL invent no customer, region, uptime commitment, or benchmark claim.

#### Scenario: Two loads agree
- **WHEN** the demo is opened twice and compared at the same elapsed second
- **THEN** it shows the same nodes, rates and histories

#### Scenario: Totals agree with members
- **WHEN** a reader adds the demo's per-node request rates
- **THEN** the sum equals the fleet rate, and the shares displayed against it sum to that total

### Requirement: The fleet overview draws the nodes' shares as a graph
The fleet overview SHALL draw one mark per node around the fleet total, with each node's spoke width and mark size representing its share of requests and its colour representing health. The graph SHALL use the same snapshot rows as the membership table, SHALL NOT invent peer links, SHALL remain legible without motion, and SHALL let the reader open a node without a pointer.

#### Scenario: One mark per member
- **WHEN** the fleet overview renders
- **THEN** the graph carries exactly one mark per membership row and identifies the busiest node

#### Scenario: A node opens from the graph
- **WHEN** a pointer chooses a node mark or its label, or the reader focuses that node and presses Enter or Space
- **THEN** the node view opens for that node, with the same result as choosing its membership row

#### Scenario: The graph agrees with the rows
- **WHEN** a node's share is compared between the graph and its membership row
- **THEN** both come from the same snapshot value

#### Scenario: Lost capacity is drawn as lost
- **WHEN** a node is unreachable, stale, or carries no measurable share
- **THEN** its mark is drawn as lost rather than as a node carrying traffic

#### Scenario: No invented topology
- **WHEN** the fleet has no measured peer relationship
- **THEN** the graph draws only hub-to-node spokes and no peer-to-peer edges

#### Scenario: The numbers have a text alternative
- **WHEN** the graph is read by assistive technology
- **THEN** its summary names the node count, the busiest node and what size and colour encode, and the membership table carries the same numbers with the drill-down

#### Scenario: Motion explains flow
- **WHEN** the reader allows motion
- **THEN** each spoke may carry a pulse from the node toward the fleet total, and the graph stops that motion when it is offscreen or the reader prefers reduced motion

#### Scenario: Motion is not required
- **WHEN** the reader prefers reduced motion
- **THEN** the graph remains complete without animation, with the same share and health encoding

### Requirement: The node view shows where executed time goes
The node view SHALL draw the mean per-executed-request composition of dispatch wait, admission wait and inference run from the model diagnostics, and SHALL state the share of the window's lookups the cache served. When the phase means or the cached share are missing, the composition SHALL read unavailable rather than zero.

#### Scenario: One phase holds the tail
- **WHEN** a model's diagnostics carry dispatch, admission and run means
- **THEN** the bar and its legend show each phase's share and mean time per run, so the dominant phase is visible without opening the events

#### Scenario: Cache masks the executed work
- **WHEN** most of the window's lookups were cache-served
- **THEN** the composition states that it covers only the requests that ran and names the cached share

#### Scenario: Attribution is missing
- **WHEN** the node reports no per-run means or no cached share
- **THEN** the composition and its legend are replaced by an unavailable note, not zero-width segments

### Requirement: The fleet overview leads with the operator action
The fleet overview SHALL render the fleet-level advice as a leading action block: the resource in a tag, the advice sentence, and a control that opens the first node named. When the evidence supports no action, the block SHALL state that explicitly instead of disappearing. The node and model views SHALL give their own advice the same labelled treatment.

#### Scenario: A resource binds
- **WHEN** the fleet advice names a resource and a first node
- **THEN** the action block shows the resource tag, the advice sentence, and a control that opens that node's view

#### Scenario: No action is supported
- **WHEN** no resource binds, no advice exists and no first node is named
- **THEN** the block says that the current evidence supports no action rather than showing an empty or hidden panel

#### Scenario: A node carries advice
- **WHEN** a node or model reports its own advice
- **THEN** the node view leads with its own action block and the model view labels its advice, so neither is buried below the diagnostics

### Requirement: Colour and shape carry one meaning across the dashboard
Health and priority colours SHALL mean the same thing in the graph, the load distribution, the membership badges and the action block: paper is healthy, amber is degraded, orange is critical or the first node to inspect, and grey or dashed is lost or unavailable. A legend SHALL state the mapping, and no status SHALL rely on colour alone.

#### Scenario: The legend matches the marks
- **WHEN** the graph and membership badges are compared
- **THEN** a healthy node is paper in both, a degraded node is amber, a critical node is orange, and a lost node is grey or dashed

#### Scenario: The first node is a ring, not a fill
- **WHEN** the first node to inspect is also healthy
- **THEN** its fill stays the healthy paper and an orange ring and lane mark it as the first node, so its health is not overwritten

#### Scenario: Status is not colour-only
- **WHEN** a reader cannot distinguish the colours
- **THEN** the node label, the membership badge text and the accessible names still state health and the first node

### Requirement: The fleet overview shows load distribution
The fleet overview SHALL draw a load distribution bar with one segment per node that carries a measured request share, sized by that share, filled by health, and marked for the first node to inspect. The bar SHALL use the same snapshot values as the graph and membership rows and SHALL state any nodes that carry no measured share.

#### Scenario: One segment per measured node
- **WHEN** the fleet overview renders reachable nodes
- **THEN** the bar has one segment per node with a measured share, in membership order

#### Scenario: The first node is marked
- **WHEN** a first node is named
- **THEN** its segment carries the orange stripe and the bar's foot names it with its share

#### Scenario: Lost nodes are not given traffic
- **WHEN** a node is unreachable, stale or has no measured share
- **THEN** the bar does not draw traffic for it and the foot states how many nodes carry no measured share

### Requirement: The graph previews a node's recent traffic
The fleet graph SHALL show a node's request-rate history when the pointer enters or the node receives keyboard focus, without navigating away. The preview SHALL state the node's current request rate, share, p95 and health, and SHALL reset when the pointer or focus leaves. The same numbers SHALL remain available in the membership table and the node view.

#### Scenario: Hovering a node previews traffic
- **WHEN** a pointer enters a graph node
- **THEN** a preview shows that node's last five minutes of requests per second with its current rate, share, p95 and health

#### Scenario: Keyboard focus previews traffic
- **WHEN** a node receives keyboard focus
- **THEN** the same preview updates without opening the node

#### Scenario: The preview clears
- **WHEN** the pointer or focus leaves the node
- **THEN** the preview returns to its resting prompt

#### Scenario: No traffic is measured
- **WHEN** a node has fewer than two measured request samples
- **THEN** the preview says the history is unavailable instead of drawing a flat line
