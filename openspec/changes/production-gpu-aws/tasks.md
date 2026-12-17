# Tasks

## 1. Configuration and fingerprint

- [x] 1.1 Add `ExecutionProvider string` (`yaml:"execution_provider"`), `CUDADeviceID int` (`yaml:"cuda_device_id"`), and `BatchDeterminismTolerance *float64` (`yaml:"batch_determinism_tolerance"`) to `config.ModelConfig`; add `ONNX string` (`yaml:"onnx"`) to `config.ImageConfig`. Set defaults during config loading/apply-defaults: provider `auto`, device id `0`, tolerance unset.
- [x] 1.2 Validate new fields during config loading: reject unknown providers (only `auto`, `cpu`, `cuda`), negative `cuda_device_id`, and negative `batch_determinism_tolerance`, naming the model and field. Reject `image.onnx` when the parent has no `image:` block if that is structurally invalid; otherwise accept and validate path existence/readability at model-load/fingerprint time as existing image graph paths do.
- [x] 1.3 Add CLI model flags `-model-execution-provider`, `-model-cuda-device-id`, `-model-batch-determinism-tolerance`, and `-model-image-onnx`, wiring them through the existing model flag helpers to the same fields.
- [x] 1.4 Extend config tests (`internal/config/config_test.go` and/or `config_extra_test.go`) for defaults, valid values, invalid provider/device/tolerance, CLI flags, and image config parsing.
- [x] 1.5 Update model fingerprint code and tests so `execution_provider`, `cuda_device_id`, effective batch-determinism tolerance, and `image.onnx` (path/content identity) participate in the fingerprint; unreadable `image.onnx` returns a fingering error. Add tests asserting a change in each input changes the fingerprint.

## 2. ONNX provider resolution and CUDA sessions

- [x] 2.1 Add execution-provider types and helpers in `internal/onnx` (e.g. `Provider` constants `auto`, `cpu`, `cuda`, resolved provider config with device id, and a pure `ResolveProvider(configured string, deviceID int, cudaAvailable func(int) error)` seam). Keep CPU as the zero-effect path.
- [x] 2.2 Add CUDA availability detection and session option wiring in `internal/onnx/runtime.go`: create `ort.CUDAProviderOptions`, `Update` with `device_id`, and `AppendExecutionProviderCUDA` for CUDA; destroy options after use. Make availability testable via an injectable seam (`cudaProviderAvailable`/equivalent) so tests can simulate available, unavailable, and device errors without a GPU.
- [x] 2.3 Change `onnx.NewRuntimeSessionFromBytes` and `onnx.NewNamedRuntimeSessionFromBytes` to accept the resolved provider/device config and apply it in shared session options construction. Preserve external-initializer folder, graph optimization, execution mode, thread settings, and destroy-on-error cleanup. Add unit tests for provider propagation, explicit CUDA failure errors, and resource cleanup, plus a CUDA-guarded integration test that skips on hosts without CUDA.
- [x] 2.4 Implement explicit `cuda` failure with an error naming provider `cuda`, device id, and underlying CUDA error; implement `auto` fallback to CPU only when CUDA availability fails, recording a reason. Ensure no CPU fallback is silently substituted for an explicit `cuda` request.
- [x] 2.5 Add a boot log line in the registry per loaded model reporting configured provider, resolved provider, device id, and reason (greppable stable format such as `execution_provider=... configured=... device=... reason=...`).

## 3. Registry wiring and GPU session sizing

- [x] 3.1 Add resolved-provider state to `registry.ModelEntry` (set once per model before session creation, safe for lazy concurrent loads) and a resolver method that uses the ONNX seam. Add unit tests for auto/CUDA/unavailable-CUDA resolution and lazy `EMB.INFO` reporting `resolved=pending` without forcing load.
- [x] 3.2 Thread the resolved provider config through the `newRuntimeSession` and `newNamedSession` seams and through all callers: `ensurePool`, `openScriptResources`, and `buildImageResources`/`openImageResources`; update test seams in `internal/registry` to retain existing fake behavior.
- [x] 3.3 Implement provider-aware sizing: when resolved provider is `cuda`, default unset `workers`, `script_workers`, and image session count to 1; skip CPU calibration/layout auto-tune and CPU policy session multiplication; honor explicit `workers`/`script_workers`; keep CPU calibration, CPU admission gates, and layout reporting unchanged for resolved `cpu`. Add tests for GPU defaults, explicit overrides, CPU parity, and session cleanup on failure.
- [x] 3.4 Update boot/model layout reporting and `internal/server/info.go` `EMB.INFO` / `EMB.STATS` fields to expose `execution_provider` (configured), `execution_provider_resolved` (`cpu|cuda|pending`), `execution_provider_reason`, and `cuda_device_id`; update INFO/STATS tests and existing field-count assertions.
- [x] 3.5 Verify serialization/resource lifecycle: all provider-configured sessions close exactly once on pool construction failure and registry shutdown; add or extend lifecycle tests for the new paths.

## 4. Optional independent image graph (SigLIP2 split exports)

- [x] 4.1 Add an `imageGraphPath(cfg)` helper returning `cfg.Image.ONNX` when set and `cfg.ONNX` otherwise; use it for image input/output metadata reads, image `os.ReadFile`, named-session creation, and image plan error messages in `internal/registry/image.go`.
- [x] 4.2 Update image preprocessing plan resolution to resolve `preprocessor_config.json` and model `config.json` metadata beside the image graph directory when `image.onnx` is set, preserving explicit config → `preprocessor_config.json` → preset → graph → default precedence. Keep dimension pairing against `cfg.Dim`, cache keys unchanged, and image graph provider equal to the model's resolved provider.
- [x] 4.3 Add tests for: shared-graph behavior with no `image.onnx`, split SigLIP2 text/vision config (using fixtures or injected graph metadata), missing/unreadable `image.onnx` error, preprocessing metadata beside `vision_model.onnx`, dimension mismatch rejection, and CUDA provider propagation to image sessions.
- [x] 4.4 Add/adjust documentation examples for fused and split SigLIP2 configs in `docs/configuration.md` and `docs/image-models.md`, including explicit `preset: siglip`, `size: 224`, outputs, tokenizer/text settings, and the `EMB` + `EMB.IMG` pairing check.

## 5. Provider-aware batch determinism and observability

- [x] 5.1 Add effective tolerance resolution: CPU always uses `0` (byte-exact), CUDA uses explicit `batch_determinism_tolerance` when set or `1e-4` by default; negative values are rejected. Add a pure helper and tests for all combinations.
- [x] 5.2 Extend `internal/pipeline/determinism.go` with a tolerance-aware float32 comparison: byte equality first, exact fail when tolerance 0, per-element absolute difference within tolerance otherwise, and reject distinct NaN/non-finite values. Add table tests for exact match, within-tolerance, out-of-tolerance, tolerance 0, NaN, infinity, length mismatch, and mixed finite/non-finite values.
- [x] 5.3 Wire tolerance into the load-time determinism probe in `internal/registry/registry.go` and update probe callers/tests; failed probes still disable batching with the existing degradation reason. Report `batch_determinism_tolerance` in `EMB.INFO` and `EMB.STATS`.
- [x] 5.4 Add tests covering CPU byte-exact behavior, CUDA tolerance acceptance, tolerance failure degradation, `0` restoring byte-exact comparison, and INFO/STATS tolerance reporting.

## 6. CUDA container and AWS GPU deployment

- [x] 6.1 Add `CUDA_VERSION` and `CUDNN_VERSION` pins to `.github/versions.env` (with the existing ORT/tokenizer pins) and document their compatibility with the ONNX Runtime GPU package version.
- [x] 6.2 Add `Dockerfile.cuda` for linux/amd64: builder downloads `Microsoft.ML.OnnxRuntime.Gpu` at the pinned `ORT_VERSION` with the existing version-mismatch guard, builds `emb` (and helper binaries consistent with `Dockerfile`), and runtime uses a pinned NVIDIA CUDA/cuDNN runtime base (no bundled NVIDIA driver), copies ONNX Runtime GPU libraries, installs CA certificates + `redis-tools`, exposes RESP port `6379`, and preserves `emb -config /etc/emb/config.yaml` entrypoint. Validate image libraries with `ldd`/startup smoke in CI.
- [x] 6.3 Add a `just docker-cuda` (or equivalent documented build target) and a CI job in `.github/workflows/ci.yml` triggered by changes to `Dockerfile.cuda`, `.github/versions.env`, or its build inputs; the job builds the CUDA image and fails on broken base/package/version inputs. Keep existing CPU image jobs intact.
- [x] 6.4 Add AWS deployment fixtures under `deploy/aws/` (ECS task definition and EKS Deployment/Service) and `docs/aws-gpu-deployment.md` covering GPU EC2/ECS/EKS prerequisites (NVIDIA container runtime/device plugin, GPU instance families), ECR build/push, model/config volume mounts, TCP NLB/Service exposure, RESP `PING` health/readiness checks, `execution_provider: auto|cuda`, and the explicit statement that SageMaker AI endpoints need a separate HTTP adapter. Ensure examples do not require `/ping` or `/invocations` HTTP endpoints.
- [x] 6.5 Add an optional GPU smoke script/check (documented and guarded by GPU availability) that starts the CUDA image with `--gpus all`, mounts a model/config, verifies `PING`, `EMB`, and `EMB.INFO` provider fields; document the limitation that CI image build alone does not test driver initialization.

## 7. Documentation, release hygiene, and verification

- [x] 7.1 Update `docs/configuration.md`, `docs/commands.md` (provider INFO fields only if command fields are documented), `docs/image-models.md`, `CHANGELOG.md`, and relevant README deployment links with the new config fields, provider resolution semantics, SigLIP2 split export example, batch tolerance behavior, and AWS CUDA image usage.
- [x] 7.2 Document the fingerprint/snapshot invalidation behavior when provider or tolerance changes and the GPU worker/VRAM sizing guidance.
- [x] 7.3 Run focused checks after implementation: `go test ./internal/config/ ./internal/onnx/ ./internal/pipeline/ ./internal/registry/ ./internal/server/ -count=1`, `CGO_ENABLED=0 go build ./internal/onnx` if build tags allow, `just lint`, and the repository's documented `nix develop` build/test commands; add/run a real-CUDA guarded test on a GPU host when available.
- [x] 7.4 Run the CUDA and CPU image build checks in CI/local Docker where available, and verify `docker build -f Dockerfile.cuda` downloads pinned versions and fails on an intentionally mismatched `ORT_VERSION` build arg.
- [x] 7.5 Ensure no unrelated existing tests or docs are broken by additive INFO fields/config fields; update all existing assertions that pin exact INFO field counts, fingerprint inputs, or session constructor seams.
