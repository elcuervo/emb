# emb-web-monitor Specification

## Purpose

A self-contained, read-only HTTP application that lets operators inspect a live EMB node or fleet from a browser without installing a remote observability service or exposing EMB commands to viewers.

## Requirements

### Requirement: The sidekick serves a configured EMB node or fleet
The sidekick SHALL accept one or more operator-configured EMB node specifications and serve a browser monitor for those nodes over HTTP. A single-node configuration SHALL open the node dashboard; a multi-node configuration SHALL open the fleet overview and allow drill-down to any node.

#### Scenario: One node
- **WHEN** an operator configures one reachable EMB address and opens the sidekick URL
- **THEN** the node dashboard displays that node's live measurements without an empty fleet shell

#### Scenario: Fleet and node drill-down
- **WHEN** an operator configures multiple EMB nodes or a name resolving to multiple nodes
- **THEN** the first view is the fleet overview, and choosing a node opens that node's dashboard with a way back to the fleet

#### Scenario: Missing targets
- **WHEN** the sidekick starts with no node specification
- **THEN** it exits non-zero with a diagnostic identifying the missing target instead of serving a misleading empty dashboard

### Requirement: The sidekick discovers and tracks fleet membership
The sidekick SHALL expand operator-configured DNS node names and maintain distinct, stable node identities as records change. An answering node whose DNS record disappears SHALL remain visible as orphaned until it becomes unreachable; a newly resolved node SHALL join without a sidekick restart.

#### Scenario: New peer appears
- **WHEN** a monitored DNS name begins resolving to another EMB node
- **THEN** the new node appears and is sampled without a browser or sidekick restart

#### Scenario: DNS loses a responsive peer
- **WHEN** a previously discovered node is no longer returned by DNS but still answers
- **THEN** it remains in the fleet as orphaned and continues contributing to aggregate measurements

#### Scenario: Unreachable node does not hide peers
- **WHEN** one fleet node cannot be polled
- **THEN** reachable peers keep updating and the failed node remains visible with its connection state and last successful sample time

### Requirement: One monitoring workload serves all viewers
The sidekick SHALL poll each configured EMB node independently on a bounded cadence, keep only a bounded recent history, and distribute the resulting samples to all viewers. Viewer count SHALL NOT multiply upstream polls, and a slow viewer SHALL NOT stall sampling or another viewer.

#### Scenario: Concurrent browsers
- **WHEN** several browsers watch the same fleet
- **THEN** each sees the same live measurements while each EMB node is polled once per sampling interval

#### Scenario: Stalled node
- **WHEN** one EMB node stops answering during a poll
- **THEN** polling and updates for other nodes continue on schedule

#### Scenario: Late viewer
- **WHEN** a viewer opens the page after monitoring has been running
- **THEN** the latest complete sample and available recent history are displayed without waiting for a new full history window

### Requirement: The fleet overview tells the operational story
The fleet overview SHALL show current fleet health, aggregate throughput and recent latency, node membership and load distribution, and one stable row per node with reachability, freshness, rates, and a link to its detail. An idle reachable node SHALL not be presented as disconnected or faulty solely because it received no traffic.

#### Scenario: One node is slow or disconnected
- **WHEN** one of several monitored nodes is degraded, stale, or unreachable
- **THEN** the fleet view identifies that node, states the reason, and keeps healthy peers distinguishable

#### Scenario: Idle node
- **WHEN** a node answers polls but handles no requests
- **THEN** its row says idle rather than treating lack of traffic as a connection failure

#### Scenario: Counter reset
- **WHEN** a node restarts and reports smaller cumulative counters
- **THEN** its computed rates are rebased rather than spiking or going negative

### Requirement: Node and model views expose measured diagnostics
The node view SHALL show recent request/token rates, request latency distribution, error rate, cache activity, memory and CPU usage, connection/load state, and the loaded models' own measured activity. Selecting a model SHALL expose its available latency, errors, run/dispatch/admission evidence and identity without assigning unmeasured phases to it.

#### Scenario: Inspect a busy model
- **WHEN** a loaded model serves requests
- **THEN** its view shows its measured recent rates and latency alongside its inference and wait evidence where reported

#### Scenario: Older node omits attribution
- **WHEN** an EMB node does not report per-request phases or a CPU plan
- **THEN** those fields are absent or marked unavailable, not displayed as measured zeroes

#### Scenario: No requests yet
- **WHEN** the node is reachable but no recent requests have completed
- **THEN** the latency and event views explicitly say there is no recent sample rather than inventing values

### Requirement: Recent events are useful without exposing payloads
The sidekick SHALL display recent completed-request events, including available model, time, latency, error, cache-path and measured phase information. It SHALL NOT display request texts, embedding bytes, credentials, or raw authentication configuration.

#### Scenario: Error investigation
- **WHEN** a recent request fails
- **THEN** the event appears with its model, latency, and failure state but no input payload

#### Scenario: Bounded event history
- **WHEN** more events arrive than fit the recent monitoring window
- **THEN** old events are discarded and the page does not imply they remain available

### Requirement: The browser experience is operable and accessible
The sidekick SHALL present a responsive, purpose-built visual dashboard with readable charts and legible numeric alternatives, usable keyboard controls, visible focus, semantic labels and statuses, and an update rhythm that does not overwhelm assistive technology. Motion SHALL respect reduced-motion preference and never be the only way to understand state.

#### Scenario: Narrow screen
- **WHEN** an operator opens the monitor on a narrow viewport
- **THEN** node/model information remains legible and navigable without shrinking the entire dashboard into an unreadable terminal grid

#### Scenario: Keyboard and screen reader
- **WHEN** an operator navigates without a pointer or reads the page with assistive technology
- **THEN** views, node/model choices, chart summaries, and connection state remain available as text and controls with meaningful labels

#### Scenario: Reduced motion
- **WHEN** the browser requests reduced motion
- **THEN** optional transitions stop while all measurements and status changes remain visible

### Requirement: Missing and stale data never look live
The sidekick SHALL distinguish starting, connected, idle, stale, disconnected, and authentication-failure states, show the time of the last successful sample, and recover automatically when a node or browser stream reconnects. A lost stream SHALL NOT present the last measurement as current.

#### Scenario: EMB restarts
- **WHEN** a monitored node goes away and returns
- **THEN** its stale/unavailable state is shown, sampling resumes automatically, and new counters are rebased

#### Scenario: Browser stream interrupted
- **WHEN** the browser stops receiving updates
- **THEN** it shows a reconnecting or stale indication until fresh data arrives

### Requirement: Monitoring is read-only and targets are not browser-controlled
The HTTP surface SHALL expose only the monitor and its read-only data endpoints. Browser requests SHALL NOT be able to submit EMB commands, change monitoring targets, change node settings, or induce connections to arbitrary addresses. The listener SHALL default to loopback and require an explicit operator choice to bind a network-reachable address.

#### Scenario: Command submission refused
- **WHEN** a viewer posts a command or attempts to change a target through HTTP
- **THEN** the sidekick rejects it without forwarding a command or dialing that target

#### Scenario: Default listener
- **WHEN** the sidekick is started without a listener override
- **THEN** the HTTP listener is reachable only on loopback

#### Scenario: Private-network listener
- **WHEN** an operator explicitly binds the sidekick to a VPC interface
- **THEN** the monitor is reachable on that interface and the documentation states that ingress restriction is the operator's access-control boundary

### Requirement: Protected EMB nodes remain protected
The sidekick SHALL support authenticated and TLS-protected upstream EMB nodes with server-name verification. Credentials SHALL not be sent to browsers, logged, or embedded in browser assets; a rejected password or failed certificate check SHALL be reported as an affected-node connection state rather than silently accepting an insecure fallback.

#### Scenario: TLS with DNS discovery
- **WHEN** a discovered node has a certificate for its DNS name
- **THEN** the sidekick verifies that name even if it dials the node's resolved address

#### Scenario: Authentication fails
- **WHEN** the monitored node rejects the configured credential
- **THEN** that node is marked as failing authentication without exposing the credential

### Requirement: The sidekick runs without external services or fetched assets
The distributed sidekick SHALL serve its own browser assets and SHALL need no internet access, CDN, remote fonts, hosted service, external database, or package manager at runtime. Its only upstream application connections SHALL be to operator-configured EMB nodes; DNS resolution for configured names MAY use the VPC resolver. The build SHALL introduce no new third-party dependency.

#### Scenario: Air-gapped operation
- **WHEN** the sidekick and EMB nodes run in a closed VPC with no internet route
- **THEN** the operator can load the page and inspect live data without a request to an external origin

#### Scenario: No external asset request
- **WHEN** a browser loads every monitor view
- **THEN** scripts, styles, fonts if any, and data all come from the sidekick's own origin

### Requirement: Installation and offline limitations are explicit
The sidekick SHALL document its invocation for one node and a fleet, secure upstream configuration, private HTTP binding, and the retention boundary. It SHALL NOT advertise persistent history or alerts when only live in-memory measurements are available.

#### Scenario: Restart loses recent history
- **WHEN** the sidekick is restarted
- **THEN** it starts a new recent window, and the UI does not claim that pre-restart samples are available

### Requirement: The fleet overview carries the sizing advice
The sidekick SHALL show, on the fleet overview, the fleet-level sizing advice derived from the monitored nodes' measured evidence — the same advisory sentence the `emb-top` fleet view states for the same nodes. It SHALL show no advice when that evidence supports none.

#### Scenario: A resource binds somewhere in the fleet
- **WHEN** one or more reachable nodes' measured evidence makes a resource or the node count the fleet's constraint
- **THEN** the fleet overview shows the advisory sentence naming what to change and, when one exists, the node to inspect first

#### Scenario: Quiet fleet
- **WHEN** no reachable node's measured evidence supports a sizing action and no node stands out from its peers
- **THEN** the fleet overview shows no advice block rather than an empty or placeholder note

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
