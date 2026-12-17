# execution-providers Specification

## Purpose
Selects and isolates the ONNX Runtime execution provider per model so `emb` can use CUDA GPUs on AWS hosts while preserving deterministic CPU behavior and clear diagnostics when GPU execution is unavailable.

## Requirements

### Requirement: Per-model execution provider configuration and resolution

The server SHALL accept a per-model `execution_provider` value of `auto` (default), `cpu`, or `cuda`, and a non-negative `cuda_device_id` (default `0`). An unknown provider or negative device id SHALL fail configuration loading with an error naming the model and field.

`auto` SHALL resolve deterministically to `cuda` when the linked ONNX Runtime has a usable CUDA execution provider and a CUDA device can be initialized for the configured device id; otherwise it SHALL resolve to `cpu`. Resolution SHALL happen once when the model's resources are loaded and SHALL NOT run a latency benchmark. Explicit `cpu` SHALL always resolve to CPU. Explicit `cuda` SHALL fail model load when CUDA is unavailable or cannot be initialized, with an error naming the requested provider, device id, and underlying cause; it SHALL NOT silently fall back to CPU.

The resolved provider SHALL apply to every ONNX session belonging to the model: embedding, image, scripted named sessions, and any preload paths.

#### Scenario: Auto selects CUDA when usable

- **WHEN** a model has `execution_provider: auto` and the linked runtime can initialize CUDA on device `0`
- **THEN** model loading resolves `execution_provider` to `cuda`
- **AND** embedding, image, and scripted sessions for that model are opened with the CUDA execution provider

#### Scenario: Auto falls back to CPU when CUDA is unusable

- **WHEN** a model has `execution_provider: auto` and the runtime has no CUDA provider or device initialization fails
- **THEN** model loading resolves `execution_provider` to `cpu`
- **AND** loading succeeds with CPU sessions
- **AND** the fallback reason is recorded for logs and `EMB.INFO`

#### Scenario: Explicit CUDA fails loudly when unavailable

- **WHEN** a model has `execution_provider: cuda` and CUDA is unavailable or the device cannot be initialized
- **THEN** model loading fails with an error naming CUDA, the device id, and the underlying error
- **AND** no CPU session is silently substituted

#### Scenario: Explicit CPU wins on a GPU host

- **WHEN** a model has `execution_provider: cpu` on a host with a usable GPU
- **THEN** all of that model's sessions run on the CPU execution provider

#### Scenario: Invalid provider configuration is rejected

- **WHEN** a model declares `execution_provider: metal` or `cuda_device_id: -1`
- **THEN** configuration loading fails with an error naming the model and invalid field

### Requirement: CUDA session configuration

When the resolved provider is `cuda`, ONNX Runtime session options SHALL enable the CUDA execution provider with the configured `cuda_device_id`, retain CPU execution for graph nodes the CUDA provider does not support, and preserve the existing external-initializer folder, graph optimization, execution-mode, and thread settings. CUDA session options SHALL NOT require a model re-export or a separate graph format; existing ONNX artifacts SHALL be used.

#### Scenario: CUDA session uses the configured device

- **WHEN** a model resolves to `cuda` with `cuda_device_id: 1`
- **THEN** its ONNX session options request CUDA device id `1`
- **AND** unsupported graph nodes remain eligible for ORT's CPU fallback

#### Scenario: Session resource setup remains valid on CUDA

- **WHEN** a model with external initializer sidecars resolves to `cuda`
- **THEN** the external-initializer folder option and session ownership/close behavior match the CPU path

### Requirement: Provider-aware GPU session sizing

When a model resolves to `cuda`, unset `workers`, `script_workers`, and image-session counts SHALL resolve to one session for that model. CPU-derived worker auto-tuning, CPU budget calibration, and CPU spinning/concurrency policy SHALL NOT multiply GPU sessions or choose a GPU layout. Explicit `workers` and `script_workers` values SHALL remain authoritative. CPU providers SHALL retain their existing calibration and sizing behavior.

#### Scenario: Default GPU model uses one session

- **WHEN** an embeddable model resolves to `cuda` with `workers` and `script_workers` unset
- **THEN** its embedding, scripted, and image session pools each open one session
- **AND** no CPU calibration trial is run to select its GPU layout

#### Scenario: Explicit GPU worker count is honored

- **WHEN** a model resolves to `cuda`, declares `workers: 2`, and sets `batching.timeout: 0`
- **THEN** the embedding pool opens two sessions as configured

#### Scenario: CPU behavior is unchanged

- **WHEN** a model resolves to `cpu`
- **THEN** existing worker/thread auto-tuning, calibration, admission, and layout reporting behavior is unchanged

### Requirement: Execution-provider diagnostics and observability

The server SHALL log the configured and resolved provider, device id, and resolution reason in a greppable boot line per loaded model. `EMB.INFO <model>` SHALL expose `execution_provider` (configured), `execution_provider_resolved` (`cpu`, `cuda`, or `pending` before the model is loaded), `execution_provider_reason`, and `cuda_device_id`. `EMB.STATS` SHALL expose the resolved provider for loaded models. Querying `EMB.INFO` for a lazy, unloaded model SHALL NOT trigger loading.

#### Scenario: Loaded CUDA model reports provider details

- **WHEN** a loaded model resolved to CUDA on device 0 because auto detected an available GPU
- **THEN** `EMB.INFO <model>` reports configured `auto`, resolved `cuda`, device id `0`, and an availability reason
- **AND** the boot log contains the same provider decision on a greppable line

#### Scenario: Loaded CPU fallback reports why

- **WHEN** `execution_provider: auto` resolved to CPU because CUDA could not initialize
- **THEN** `EMB.INFO <model>` reports resolved `cpu` and a reason naming the unavailable CUDA provider/device

#### Scenario: Lazy model reports pending without loading

- **WHEN** `EMB.INFO` is called for a model with `preload: false` that has not been used
- **THEN** the reply reports the configured provider and resolved `pending`
- **AND** the model remains unloaded
