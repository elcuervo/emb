# Spec Delta

## ADDED Requirements

### Requirement: Inference benchmarks count completed work
The local inference report SHALL separate single `EMB`, serial and parallel pairs of `EMB`, and one two-model `EMB.MULTI`. It SHALL exclude setup and warmup, reconcile offered pairs with completions, drops and errors, and distinguish cache-served legs, successfully inferred rows and inference runs. CPU per inferred row SHALL be unavailable when no rows ran or attribution is incomplete.

#### Scenario: Warm workload has no inferred rows
- **WHEN** every measured leg is a cache hit
- **THEN** the report SHALL show zero inferred rows, zero runs and no numeric CPU-per-row estimate
- **AND** preparation of the warm corpus SHALL NOT contribute to measured latency, CPU or counts

#### Scenario: Batch coalescing and mixed hits
- **WHEN** two successful single-text legs share an inference run and a third leg hits cache
- **THEN** the report SHALL count two inferred rows, one run and one cached leg, regardless of the number of cache probes

#### Scenario: Unsuccessful responses cannot inflate throughput
- **WHEN** a command returns a RESP error, an unexpected null, a malformed reply or an embedding with the wrong dimension, or a connection fails
- **THEN** the affected pair SHALL count as an error, not a completion, and the cell SHALL NOT support a speedup claim
- **AND** dropped work SHALL remain visible separately from attempted work

### Requirement: Inference improvements require comparable evidence
An inference optimization report SHALL identify the measured bottleneck, include a benchmark covering the changed path, and compare repeated baseline and candidate runs under the same workload and host conditions. It SHALL report correctness, uncertainty and limits separately from measured improvements.

#### Scenario: Reproducible comparison
- **WHEN** an optimization is proposed for retention
- **THEN** the report SHALL connect profile or phase evidence to the targeted cost and give before and after throughput, p50/p95/p99, CPU per completed unit, allocation cost and memory use with units, scope and spread
- **AND** it SHALL show output parity, comparable offered work, errors and drops, and whether the targeted improvement exceeds same-build measurement noise without a material regression in the controls

#### Scenario: Inconclusive data
- **WHEN** the effect is within noise, required model inputs are missing, or comparable samples are unavailable
- **THEN** the report SHALL identify the limitation and SHALL NOT claim an improvement from those samples

#### Scenario: Host is not qualified
- **WHEN** local diagnostic runs occur on an unqualified host
- **THEN** they SHALL be labelled exploratory and SHALL NOT establish a production baseline or absolute regression gate
