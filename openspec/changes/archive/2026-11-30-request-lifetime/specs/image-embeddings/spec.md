# Spec Delta

## ADDED Requirements

### Requirement: Image inference honors the admission deadline

`EMB.IMG` and `EMB.IMGMULTI` SHALL acquire CPU admission under the command's admission context, so their wait is bounded by `admission_timeout` exactly as `EMB`'s is. An admitted run SHALL still complete.

#### Scenario: Image command cannot wait past admission_timeout

- **WHEN** `admission_timeout` is set and the CPU gate is saturated
- **THEN** an `EMB.IMG` request replies with the busy admission error at the deadline instead of waiting indefinitely

#### Scenario: Admitted image run completes

- **WHEN** the gate admits the image run before the deadline
- **THEN** the decode and inference complete even if they outlive `admission_timeout`
