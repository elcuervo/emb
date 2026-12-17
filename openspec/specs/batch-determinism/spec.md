# batch-determinism Specification

## Purpose
Specifies that embeddings served by a batched model are a deterministic function of the input text and the model, independent of batch composition, enforced by a load-time probe that runs by default with no configuration.

## Requirements

### Requirement: Batched embeddings deterministic per text

The server SHALL produce embeddings for a given text and model that are invariant to which other texts share its inference batch, for every model that batches under load. On the CPU execution provider the returned bytes SHALL be identical across batch compositions. On a non-CPU execution provider (including CUDA), every element of each returned embedding SHALL differ by no more than the model's effective `batch_determinism_tolerance` across batch compositions; non-finite values SHALL not compare equal under tolerance.

#### Scenario: Batch composition invariance

- **WHEN** a model serves a text in a 1-row run and in a multi-row batch run on the same process and model build
- **THEN** the returned embedding bytes SHALL be identical on CPU
- **AND** on a non-CPU provider every element SHALL be within the effective tolerance

#### Scenario: Deterministic graphs keep batching

- **WHEN** a model's graph is batch-invariant (e.g. fp32, or int8 with static activation scales)
- **THEN** batching SHALL remain enabled and the server SHALL report `batch_determinism: passed`

#### Scenario: Non-CPU provider tolerance is explicit

- **WHEN** a model resolves to a non-CPU provider and `batch_determinism_tolerance` is unset
- **THEN** the effective tolerance defaults to `1e-4`
- **AND** an explicitly configured `batch_determinism_tolerance: 0` restores byte-exact comparison

### Requirement: Load-time determinism probe

The server SHALL probe batch-determinism at model load whenever batching is enabled, caching the verdict for the model's lifetime. The probe SHALL compare outputs byte-for-byte on the CPU provider and with the effective per-element absolute tolerance on a non-CPU provider. The probe SHALL run before automatic layout calibration, so calibration is told whether the model still batches. A failed probe SHALL disable batching for the model, report the reason, and have calibration measure the single-row path; it SHALL NOT retain worker counts intended only for batching. Output correctness SHALL be preserved.

#### Scenario: Probe runs at load

- **WHEN** a model loads with `batching.timeout > 0`
- **THEN** the server SHALL embed fixed probe texts alone and co-batched and compare the outputs using the provider-appropriate rule
- **THEN** the verdict SHALL be recorded once and reused for the model's lifetime

#### Scenario: Probe skipped when batching is off

- **WHEN** a model loads with `batching.timeout: 0` (worker pool, never batched)
- **THEN** no probe SHALL run and `batch_determinism` SHALL report `untested`

#### Scenario: Probe failure

- **WHEN** a model's determinism probe fails
- **THEN** it SHALL serve single-row inference with a safe calibrated or fallback pool and a greppable degradation reason

#### Scenario: Probe passes

- **WHEN** a model's probe passes
- **THEN** calibration MAY measure batched candidates and `batch_determinism` SHALL report `passed`

### Requirement: Probe gates batching

The server SHALL disable batching for any model whose probe fails, with no policy to re-enable it.

#### Scenario: Probe failure degrades to unbatched

- **WHEN** a model's probe fails
- **THEN** the model SHALL serve unbatched (worker pool, single-row inference)
- **THEN** the server SHALL log the degradation and its reason on a greppable line

#### Scenario: Probe pass keeps batching

- **WHEN** a model's probe passes
- **THEN** batching SHALL remain enabled and the server SHALL report `batch_determinism: passed`

### Requirement: Determinism observability

The server SHALL report each model's determinism verdict, effective batching state, and effective batch-determinism tolerance.

#### Scenario: EMB.INFO and EMB.STATS surface the verdict

- **WHEN** `EMB.INFO <model>` or `EMB.STATS` is called for a model
- **THEN** the reply SHALL include `batch_determinism` (`passed`, `failed`, or `untested`), the effective `batching_timeout` after gating, and `batch_determinism_tolerance` showing the effective tolerance (`0` on CPU or when byte-exact is configured)

#### Scenario: Degradation is visible

- **WHEN** a model degrades to unbatched after a failed probe
- **THEN** the effective batching timeout SHALL read `0` and the reason SHALL be present in `EMB.INFO`
