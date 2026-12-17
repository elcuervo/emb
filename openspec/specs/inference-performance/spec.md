# inference-performance Specification

## Purpose
Specifies that `emb` MAY execute embedding post-processing (L2 normalization, mean/CLS pooling, float32 little-endian marshalling) outside the scalar Go loop — for both 2D pre-pooled models and 3D-output models — and MAY tune ONNX inference sessions and the batching window for concurrent multi-model serving, while preserving retrieval-correct embeddings (cosine ≥ 0.99 of the fp32 baseline) and the fp32 wire format.

## Requirements

### Requirement: Fast pre-pooled output path

For a pre-pooled (2D-output, `pooling: none`) model, the server SHALL return the model's pooled embedding as little-endian float32 bytes of length `dim * 4` per text, and MAY do so with minimal work (reused buffers and zero-copy marshalling). When normalization is disabled and pooling is baked into the graph, the path SHALL perform no normalization and no pooling arithmetic.

#### Scenario: Pre-pooled model returns correct bytes

- **WHEN** a model with a pre-pooled 2D output (e.g. `siglip2`, `text_embeds` at `dim` 768) is served with `pooling: none`
- **THEN** each text returns a little-endian float32 vector of length `dim * 4`

#### Scenario: Pooled-in-graph model performs no math

- **WHEN** a model with pooling and output layers baked into the graph and `normalize: false` (e.g. the custom `e5`) is served
- **THEN** the returned bytes SHALL be the model's pooled output marshalled with no additional normalization or pooling arithmetic in the server

#### Scenario: Fast path within tolerance of reference

- **WHEN** the same text is embedded via the fast pre-pooled path and via the reference scalar path
- **THEN** mean cosine between the two SHALL be ≥ 0.99, and the byte length SHALL be `dim*4`

### Requirement: Accelerated numeric normalization

The server SHALL provide an optimized (row-parallel and/or SIMD) path for L2-normalization of pre-pooled embeddings that returns the same `dim * 4` little-endian float32 format and stays within cosine ≥ 0.99 of the scalar fp32 result.

#### Scenario: Optimized L2 within tolerance

- **WHEN** a normalized pre-pooled model (e.g. `siglip2`, `normalize: true`) is served
- **THEN** each returned vector SHALL be length `dim * 4` little-endian float32
- **AND** mean cosine vs the scalar fp32 result SHALL be ≥ 0.99

### Requirement: Fast 3D pooling path

For a 3D-output model (e.g. `minilm`, `bge`) the server SHALL provide a fast host-side pooling path (mean or CLS over the attention mask plus optional L2 normalization) that returns `dim * 4` little-endian float32 bytes and stays within cosine ≥ 0.99 of the scalar fp32 result. The server MAY alternatively compute pooling inside the ONNX graph, with the same output contract.

#### Scenario: 3D model pooled fast within tolerance

- **WHEN** a model with 3D `last_hidden_state` output (e.g. `minilm`) is served
- **THEN** each text returns a length-`dim*4` little-endian float32 vector
- **AND** mean cosine vs the scalar fp32 result SHALL be ≥ 0.99

#### Scenario: Pooling-in-graph returns final vector

- **WHEN** a 3D model is served with graph-side pooling (mean-pool + L2 in the ONNX graph)
- **THEN** one inference run SHALL return the final length-`dim*4` little-endian float32 vector per text

### Requirement: Concurrent multi-model session tuning

The server SHALL allow tuning ONNX session execution (execution mode and intra-op thread count) per model so two models (e.g. `siglip2` and `e5`) serving concurrently do not unnecessarily contend for CPU, without changing the returned embeddings. When `workers` or `intra_op_threads` are unset, the server SHALL select them by bounded local calibration after the batch determinism probe, obeying the process CPU share and the conservative model-size memory estimate, and SHALL fall back safely when no candidate qualifies. Explicit settings SHALL remain authoritative, and shared process admission SHALL cover embedding, script, and image runs.

#### Scenario: Two models served concurrently

- **WHEN** an `EMB.MULTI` embeds the same text through two models
- **THEN** both models SHALL return correct, length-`dim*4` embeddings
- **AND** their ONNX runs SHALL share the process admission budget

#### Scenario: Default configuration

- **WHEN** models are configured without worker or thread overrides
- **THEN** the server SHALL calibrate each embeddable model at load and serve valid embeddings

#### Scenario: Derivation uses the container budget

- **WHEN** `workers` and `intra_op_threads` are unset inside a container whose limits are smaller than the host's
- **THEN** the derived worker and thread counts SHALL be bounded by the container's process plan, not the host's totals

#### Scenario: Probe degradation

- **WHEN** a model fails batch determinism
- **THEN** its layout SHALL serve the single-row path and SHALL not retain workers intended only for batching

### Requirement: Work-conserving dispatch for unbatched pools

Unbatched embedding pools and image session pools SHALL dispatch each request to a free worker or session when one exists, rather than to a fixed round-robin index. Embeddings SHALL be unchanged.

#### Scenario: Free worker serves the request

- **GIVEN** an unbatched pool with two workers, one busy with a long request
- **WHEN** a new request arrives
- **THEN** it SHALL be served by the free worker without waiting for the busy one

#### Scenario: Embeddings unchanged

- **WHEN** the same texts are embedded before and after the dispatch change
- **THEN** the returned embeddings SHALL be byte-identical

### Requirement: Thread oversubscription warning

At boot, the server SHALL log a warning when the total intra-op threads across all loaded sessions (embedding, image and script) exceed the available cores. The warning SHALL name the contributing models with their session and thread counts. The configuration SHALL NOT be changed.

#### Scenario: Oversubscribed configuration warns

- **WHEN** a model is configured with `script_workers: 4` and `intra_op_threads: 8` on a 10-core host
- **THEN** the boot log SHALL contain a warning naming that model, 4 sessions and 8 threads

### Requirement: Local validation

The repository SHALL provide deterministic model-free tests for calibration candidate bounds and admission behavior. The full Go suite, lint/vet, and a local ONNX server smoke SHALL run inside `nix develop`.

#### Scenario: Local checks

- **WHEN** a developer runs the documented checks
- **THEN** they SHALL run without Datadog credentials or production services

### Requirement: Hot-path allocations are bounded

The served command path and the inference run path SHALL keep per-request allocations bounded by a tested budget, and a regression beyond that budget SHALL be detectable in CI.

#### Scenario: Repeated cache hits stay within budget

- **WHEN** the same command is served repeatedly from the cache
- **THEN** allocations per command SHALL stay within the recorded budget
- **AND** the budget test SHALL fail when the allocation count increases materially

#### Scenario: Admission stays within budget

- **WHEN** inference runs are admitted through the CPU gate
- **THEN** allocations per admitted run SHALL stay within the recorded budget

### Requirement: GPU provider session sizing and layout reporting

When a model resolves to the CUDA execution provider, the server SHALL default the model's embedding, image, and scripted session counts to one unless the operator explicitly configures `workers` or `script_workers`. CPU-derived automatic worker tuning, calibration trials, and CPU concurrency/spinning policy SHALL NOT choose or multiply GPU session counts. The boot log and `EMB.INFO` SHALL report that the model's layout is GPU provider sizing and name the resolved provider.

#### Scenario: GPU defaults do not multiply sessions

- **WHEN** a model with `execution_provider: cuda` resolves successfully and omits worker counts
- **THEN** embedding, image, and scripted session pools each contain one session
- **AND** no CPU calibration candidate measurement is performed for that model's layout

#### Scenario: Explicit worker override is preserved

- **WHEN** a model with `execution_provider: cuda` declares `workers: 3` and sets `batching.timeout: 0`
- **THEN** the embedding pool contains three sessions
- **AND** the layout report names the resolved provider and explicit worker count

#### Scenario: CPU layout behavior remains unchanged

- **WHEN** a model resolves to CPU with automatic workers
- **THEN** existing calibration, CPU budget admission, and thread/worker reporting behavior applies unchanged
