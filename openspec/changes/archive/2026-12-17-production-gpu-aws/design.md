# Design

## Context

See `proposal.md` for motivation. The relevant baseline behaviors are:

- `internal/onnx/runtime.go` builds ONNX Runtime session options with CPU thread/memory settings only; `NewRuntimeSessionFromBytes` and `NewNamedRuntimeSessionFromBytes` in `runtime.go` / `named.go` have no execution-provider parameter.
- `internal/registry` owns session construction through the test seams `newRuntimeSession` and `newNamedSession`:
  - embedding sessions in `ensurePool` (`registry.go`),
  - scripted sessions in `openScriptResources` (`registry.go`),
  - image sessions in `buildImageResources` (`image.go`).
- Image sessions and image graph metadata currently always use `cfg.ONNX`; `image.onnx` does not exist. SigLIP2's fused export works, but split `text_model.onnx` + `vision_model.onnx` exports require a fused graph or a config/workflow change.
- Batch determinism (`internal/pipeline/determinism.go`) compares output bytes exactly and gates batching at load. GPU reduction order can change low bits across batch compositions.
- The CPU Docker image downloads `Microsoft.ML.OnnxRuntime` from NuGet and pins `ORT_VERSION` / `TOKENIZERS_VERSION` in `.github/versions.env`. No CUDA image or AWS GPU deployment fixture exists.
- `onnxruntime_go` v1.31.0 already exposes `NewCUDAProviderOptions`, `CUDAProviderOptions.Update` (`device_id`), and `SessionOptions.AppendExecutionProviderCUDA`.

## Goals / Non-Goals

**Goals:**

- Resolve one execution provider per model at load time and use it for every session belonging to that model.
- Keep CPU behavior and configuration backward compatible when no CUDA provider/device is available.
- Make CUDA a supported first-class production path for text, image (including split SigLIP2 graphs), and scripted ONNX sessions without changing the RESP protocol.
- Make AWS GPU deployment reproducible: pinned CUDA image, CI build coverage, and ECS/EKS/EC2 TCP deployment examples.
- Make provider-dependent determinism, session sizing, and diagnostics observable.

**Non-Goals:**

- Provider benchmarking/racing at startup; `auto` is availability-based, not timing-based.
- TensorRT execution providers, automatic FP16 graph conversion, or runtime precision rewriting.
- Native CoreML/MPS backends, AWS Neuron/Inferentia/Trainium, or multi-GPU tensor parallelism.
- SageMaker managed endpoints and HTTP `/ping` / `/invocations` shims.
- Changing the embedding wire format, cache key format, or response schema beyond additive `EMB.INFO` / `EMB.STATS` fields.

## Decisions

### 1. Provider configuration and resolution live in `internal/onnx`

Add a provider value type in `internal/onnx` (for example `ExecutionProvider` with values `auto`, `cpu`, `cuda`) and a resolved provider/device struct passed into session constructors. `newSessionOptions` receives the resolved provider config:

- CPU: existing behavior unchanged.
- CUDA: construct `ort.CUDAProviderOptions`, call `Update(map[string]string{"device_id": strconv.Itoa(deviceID)})`, and call `opts.AppendExecutionProviderCUDA`; always destroy provider options after attaching.
- `auto`: run an availability check using the runtime's CUDA provider options + session-options attachment on a temporary options object (injectable seam for tests), without a model. `auto` resolves CUDA only when that succeeds for the requested device id; otherwise CPU with the stored error string as reason.
- Explicit `cuda`: if availability fails, return a model-load error naming the provider, device id, and cause. Never create a CPU session as fallback.

The registry resolves the provider once per model in `ModelEntry` (published on a `sync.Once`-style field) before opening embedding, image, or scripted sessions, then passes the resolved provider to all three session factories. Boot logging records configured provider, resolved provider, device id, and reason. `EMB.INFO` reports `pending` for lazy unloaded models and the resolved value after load; `EMB.STATS` reports resolved providers for loaded models.

Alternatives considered:

- Putting provider selection inside each session constructor: would re-probe CUDA and risk embedding/image sessions disagreeing; rejected.
- Benchmarking CPU vs CUDA at boot: shape-dependent (short requests favor CPU, batched/long favor GPU), costs startup latency, and makes behavior nondeterministic; rejected. Explicit `execution_provider` overrides remain the production control.

### 2. CUDA session paths and GPU-aware sizing

Change both ONNX session constructors (embedding and named) to accept a `ProviderConfig`/resolved provider and thread it through the registry seams used by tests. External initializer setup, graph optimization, execution mode, and thread settings remain shared; provider-specific code only configures ORT session options.

In `internal/registry`, introduce a resolved-provider gate used by:

- `ensurePool`: when resolved provider is CUDA, default `workers` to 1 if unset; skip CPU policy/calibration and CPU-specific spinning/concurrency multiplication; honor explicit `workers`.
- `openScriptResources`: same default for `script_workers`; honor explicit `script_workers`.
- `openImageResources`: same default for image session count; honor explicit `workers`.
- CPU providers keep existing `cpuPolicy`, calibration, budget gates, and layout reporting untouched.

GPU sessions use the existing tokenizer/batcher pipeline. Batch concurrency remains controlled by the existing batching timeout/max batch settings; only the number of ONNX sessions per model is capped by default.

### 3. Optional independent image graph (`image.onnx`)

Add `ONNX string` (`yaml:"onnx"`) to `ImageConfig`. Add a helper resolving the image graph path: `image.onnx` when set, otherwise the model's top-level `onnx`. Update all image-path graph accesses in `internal/registry/image.go` to use that helper:

- input/output metadata reads,
- model bytes read and named-session creation,
- image preprocessing metadata resolution (`preprocessor_config.json` / model `config.json` probing should use the image graph's directory,
- image plan diagnostics and errors naming the actual image graph path.

The dual-encoder dimension check remains between `cfg.Dim` and each image vector output; cache keys remain `img:<model>:<content-hash>:<output>` because the model identity already scopes the entry. Existing shared-graph behavior is unchanged when `image.onnx` is empty.

Alternative considered: require users to re-export a fused graph. Rejected because split SigLIP2 text/vision exports are common and production deployments often optimize/quantize the text and vision graphs independently.

### 4. Provider-aware batch determinism tolerance

Add a pointer-valued model config `batch_determinism_tolerance *float64` so unset differs from explicit `0`. Resolve the effective tolerance:

- CPU provider: `0` (byte-exact) unless an explicit non-zero tolerance was configured? To preserve CPU contract, force `0` on CPU and reject/ignore? Decision: CPU always uses `0`; explicit tolerance applies only to non-CPU providers (documented), or allow explicit override on CPU? Spec says CPU bytes identical; enforce `0` for resolved CPU to satisfy the contract.
- CUDA (non-CPU): explicit value if set, otherwise `1e-4`.
- Negative values fail config validation; `0` means byte-exact on GPU too.

Extend `internal/pipeline/determinism.go` with an embeddings comparison that:

1. returns true immediately on `bytes.Equal`;
2. when tolerance is `0`, returns false if bytes differ;
3. otherwise decodes little-endian float32 pairs, rejects NaN (and non-finite? infinities equal only if byte-identical; differing infinities fail), and requires `abs(a[i]-b[i]) <= tolerance` for every element.

Replace the exact-only probe internals with this comparator (or add a tolerance-aware probe wrapper while preserving the existing function for CPU callers). Gate batching using the resolved tolerance; report `batch_determinism_tolerance` in `EMB.INFO` / `EMB.STATS`.

Alternatives considered:

- Always byte-exact on GPU: would disable batching whenever CUDA reduction order changes low bits, defeating the GPU batching path. Rejected.
- Silent tolerance without reporting: would hide semantic differences and snapshot consistency changes; rejected.

### 5. Fingerprint and snapshot consistency

Include in `ModelEntry.Fingerprint`:

- configured `execution_provider`, `cuda_device_id`, and effective `batch_determinism_tolerance`,
- the image graph path/bytes identity when `image.onnx` differs from the top-level graph.

Fingerprint computation reads the configured image graph and fails with a clear error if unreadable. This intentionally invalidates snapshots across provider/tolerance changes because emitted float bytes can differ across providers; after upgrade, a previously persisted snapshot may be rejected once and rebuilt.

### 6. CUDA container and AWS deployment

Add `Dockerfile.cuda` (or a build target with equivalent build behavior) for linux/amd64:

- Builder stage uses the existing Go version and downloads `Microsoft.ML.OnnxRuntime.Gpu` at the pinned `ORT_VERSION` (with the same version-mismatch guard as the CPU Dockerfile), headers from `build/native/include`, and native libraries for `linux-x64`; build `emb` and helper binaries with CGo flags against `/opt/onnxruntime`.
- Runtime stage uses an NVIDIA CUDA/cuDNN runtime base compatible with the pinned ONNX Runtime GPU package (driver is provided by the host, not bundled), copies ONNX Runtime shared libraries and binaries, installs CA certificates plus `redis-tools` (for a RESP PING container healthcheck), creates `/etc/emb/config.yaml`, exposes RESP port `6379`, and keeps the existing `-config /etc/emb/config.yaml` entrypoint.
- Add `CUDA_VERSION` and `CUDNN_VERSION` (and any base-image tag pin) to `.github/versions.env`; Docker build args validate `ORT_VERSION`, `CUDA_VERSION`, and `CUDNN_VERSION` against that file.
- Add deployment fixtures under `deploy/aws/` (ECS task definition, EKS Deployment/Service manifest) and `docs/aws-gpu-deployment.md` explaining GPU node pool/device plugin requirements, ECR image push, model/config volume mounts, TCP NLB/service exposure, RESP health/readiness, and choosing `execution_provider: auto` vs `cuda`. Clearly mark SageMaker AI managed endpoints as out of scope because they require an HTTP contract.
- Add a `just docker-cuda` style local build target and a CI job that builds the CUDA image when `Dockerfile.cuda`, `.github/versions.env`, or relevant image inputs change.

Exact NVIDIA base tag and NuGet GPU package layout are verified during implementation (download/extract both in CI); no unverified floating base image is allowed.

Alternative considered: build a custom Rust/Go CUDA server or depend on libtorch. Rejected for production scope: ONNX Runtime GPU preserves the existing ONNX artifact and session abstraction, and ONNX Runtime supports CPU fallback for unsupported graph nodes by default.

### 7. Testing strategy

- Unit tests use injectable provider seams: fake CUDA availability true/false/error, assert CPU fallback vs explicit CUDA failure, provider threading into embedding/image/script sessions, GPU default session count and explicit worker override, error cleanup.
- Config tests cover defaults, validation, CLI flags, and fingerprint changes for provider/tolerance/image graph.
- Image tests cover shared graph vs `image.onnx`, split SigLIP2 configuration, missing image graph error, preprocessing metadata resolution from image directory, dim mismatch rejection, and provider propagation.
- Determinism tests cover exact CPU matching, tolerance acceptance/rejection, NaN rejection, tolerance `0`, and INFO/STATS reporting.
- A real CUDA test is guarded/skipped when CUDA is unavailable (the project's normal CPU CI must pass without a GPU); it verifies session creation and an embedding smoke test on a GPU host.
- Container CI builds the CUDA image; a GPU runtime smoke (`docker run --gpus all ...`, `PING`, `EMB`, `EMB.INFO` provider fields) is documented as a host/CI-runner check where a GPU is available.

## Risks / Trade-offs

- **CUDA package/driver version drift and missing shared libraries:** pin every version in `.github/versions.env`, fail builds on mismatch, and document CUDA/cuDNN/driver compatibility in the deployment guide. CI can prove the image builds but cannot prove driver initialization without a GPU runner; GPU smoke must run on a GPU host.
- **GPU VRAM blow-up with explicit worker counts:** default one session on CUDA; document that explicit `workers`/`script_workers` multiply CUDA contexts and should be sized from model size and VRAM.
- **Tolerance can mask real regressions:** default `1e-4` is explicit and reported, `0` restores byte-exactness, and CPU remains exact; document parity checks for fp16/quantized artifacts.
- **Split image graph preprocessing drift:** preprocessing metadata resolution must use the image graph directory and still be deterministic; tests must cover `preprocessor_config.json` beside `vision_model.onnx` and explicit-config precedence.
- **Larger image footprint and cold start:** CUDA/cuDNN runtime and GPU model weights increase image size and model load time; deployment guide recommends preloading carefully and readiness probes that reflect model readiness, not just port open.
- **Snapshot invalidation:** including provider/tolerance in fingerprints invalidates existing snapshots once; this is intentional for output consistency and should be called out in the changelog.
