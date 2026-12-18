# Spec Delta

## MODIFIED Requirements

### Requirement: Monotonic sums use delta temporality
Counters SHALL be exported as monotonic sums with delta temporality: each successful export SHALL report the increase since the last successfully exported measurement, not the cumulative total. Gauges SHALL be exported with their current value. No delta SHALL be negative, and the first successful export after startup SHALL NOT report a counter delta derived from a total accumulated before the first delivered measurement. A failed send SHALL NOT advance the reference measurement.

#### Scenario: Delta reflects the interval
- **WHEN** an export interval sees a counter increase by N since the previous export
- **THEN** the exported sum SHALL be N

#### Scenario: Counter reset
- **WHEN** the process restarts and the underlying counter resets to a lower value
- **THEN** the exported delta SHALL NOT be negative

#### Scenario: First export
- **WHEN** the first export runs after a member of the exporter starts
- **THEN** counters with no previous measurement SHALL NOT be exported with an invented delta

#### Scenario: Failed send does not erase measurements
- **GIVEN** a successful baseline exported a counter value of 10
- **WHEN** an export at value 20 fails and the next export at value 25 succeeds
- **THEN** the successful delta SHALL be 15, not 5

### Requirement: Export is failure-isolated and bounded
The exporter SHALL NOT block or slow request handling, and SHALL NOT terminate or destabilize the server when the endpoint is unreachable, slow, or returns an error. A send SHALL be bounded by a timeout; an unsuccessful payload SHALL be discarded rather than queued, but its measured counter and histogram changes SHALL remain eligible for the next successful export. Repeated failures SHALL be logged at a throttled rate rather than once per interval.

#### Scenario: Endpoint unreachable
- **WHEN** the telemetry endpoint is unreachable
- **THEN** the server SHALL continue serving requests normally
- **AND** later export attempts SHALL still occur

#### Scenario: Response lost after endpoint acceptance
- **WHEN** the endpoint accepts a payload but the sender does not receive a successful response
- **THEN** the exporter SHALL retain the measurements, and a later export MAY overlap the accepted payload; delivery is not exactly once

#### Scenario: Repeated failures are throttled
- **WHEN** the endpoint fails across many consecutive intervals
- **THEN** the failure SHALL NOT be logged once per interval

#### Scenario: Slow endpoint
- **WHEN** an export send takes longer than the request path tolerates
- **THEN** an in-flight export SHALL time out and SHALL NOT delay request processing

#### Scenario: Failed histogram interval is recovered
- **GIVEN** a successfully exported baseline histogram
- **WHEN** requests complete during a failed export and a later export succeeds
- **THEN** the later histogram SHALL include observations since that baseline, though a prior send accepted before its failure MAY cause overlap
