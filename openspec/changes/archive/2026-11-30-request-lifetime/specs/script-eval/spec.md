# Spec Delta

## ADDED Requirements

### Requirement: Scripted inference is bounded by the admission deadline

Host inference invoked from a script (`emb.embed`, `emb.run`, `emb.run_batch`, `emb.image.embed`) SHALL run under the command's admission context, so `admission_timeout` bounds its wait for CPU admission exactly as it does for `EMB`. The wall-clock deadline SHALL continue to bound VM execution. An admitted run SHALL still complete, as documented.

#### Scenario: Scripted embed cannot wait past admission_timeout

- **WHEN** `admission_timeout` is set, the CPU gate is saturated, and a script calls `emb.embed`
- **THEN** the gate wait ends at the deadline and the request replies with the busy admission error

#### Scenario: Admitted work still finishes

- **WHEN** the gate admits a scripted run before the deadline
- **THEN** the run completes even if it outlives `admission_timeout`
