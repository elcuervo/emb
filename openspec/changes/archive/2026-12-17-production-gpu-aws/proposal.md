# Proposal

## Why

`emb` currently links the CPU ONNX Runtime package and provides no way to select an execution provider. On AWS GPU instances it therefore runs entirely on CPU, and deployment requires hand-built CUDA environments. Operators also cannot point a dual-encoder model's image branch at a separate vision graph, which is the common layout for SigLIP2 exports (`text_model.onnx` + `vision_model.onnx`), and GPU providers need explicit handling for session sizing and batch-determinism tolerance so they do not silently degrade or exhaust VRAM.

This change makes GPU execution a first-class, production-ready option for AWS deployments: deterministic execution-provider selection, CUDA session support across text, image, and scripted paths, split vision-graph support for SigLIP2, and a reproducible CUDA container plus ECS/EKS/EC2 deployment artifacts.

## What Changes

- Add per-model `execution_provider: auto | cpu | cuda` (default `auto`) and `cuda_device_id` (default `0`). `auto` resolves deterministically to CUDA when a usable CUDA provider/device is available, otherwise CPU; explicit `cuda` fails model load with the provider error instead of silently falling back.
- Apply the resolved provider to every ONNX session path: embedding text sessions, image sessions, scripted named sessions, and script/image preload paths.
- Add provider-aware defaults for GPU sessions: when the resolved provider is CUDA, unset `workers` / `script_workers` and image session counts SHALL resolve to one session, CPU budget calibration and CPU-only spinning heuristics SHALL NOT multiply GPU sessions, and explicit worker counts remain authoritative.
- Add `image.onnx` (optional) on a model's `image:` block so the image branch can load a separate vision graph while the text branch keeps using `onnx`; absent `image.onnx` keeps the existing shared-graph behavior. Both branches keep the dual-encoder dimension check and preprocessing resolution uses the image graph's adjacent `preprocessor_config.json` / model metadata.
- Add provider-aware batch determinism: CPU keeps byte-exact comparison; non-CPU providers compare with a per-element absolute tolerance (`1e-4` default, configurable as `batch_determinism_tolerance`), while a failed probe still degrades to the unbatched path. Report the effective tolerance in `EMB.INFO` and `EMB.STATS`.
- Report the configured and resolved provider, device, resolution reason, and batch-determinism tolerance in boot logs, `EMB.INFO`, and `EMB.STATS`; add config CLI flags for the new model fields.
- Add a CUDA server container image (x86_64) built with the matching ONNX Runtime GPU package and pinned CUDA/cuDNN runtime libraries, plus AWS deployment documentation and ECS/EKS task/manifest examples that expose RESP over TCP (NLB) rather than assuming an HTTP endpoint.
- Add config, registry, ONNX, image, determinism, and INFO tests using provider seams so CPU CI can verify behavior without a GPU; add a guarded real-CUDA integration test.
- Update configuration/image-model docs, `CHANGELOG.md`, and benchmark guidance for GPU vs CPU and SigLIP2 split exports.

## Capabilities

### New Capabilities
- `execution-providers`: Per-model execution-provider configuration and deterministic resolution, CUDA session options, provider diagnostics, and GPU-safe session sizing across embedding, image, and scripted paths.
- `aws-gpu-deployment`: Reproducible CUDA container image, version pinning, build/CI coverage, and ECS/EKS/EC2 deployment guidance for RESP over TCP on AWS GPU instances.

### Modified Capabilities
- `model-loading`: New model config fields `execution_provider`, `cuda_device_id`, `image.onnx`, and `batch_determinism_tolerance`, validation/CLI flags, and config fingerprint coverage.
- `image-embeddings`: Optional independent image ONNX graph, image-branch provider selection, and split SigLIP2 text/vision export support while preserving dual-encoder pairing and caching.
- `batch-determinism`: Provider-aware exact vs tolerance comparison for non-CPU providers and reporting of the effective tolerance.
- `inference-performance`: GPU provider layouts bypass CPU calibration/auto-tune multiplication and report provider-aware session sizing.

## Non-goals

- A SageMaker AI managed-endpoint HTTP adapter (`/ping`, `/invocations`, port 8080, `serve` entrypoint). `emb` remains a RESP service; SageMaker endpoint hosting is a separate follow-up change.
- Native CoreML, MPS, TensorRT, or Apple Neural Engine backends; this change targets ONNX Runtime CUDA for AWS GPUs.
- AWS Inferentia/Trainium/Neuron compilation, multi-GPU tensor parallelism, or distributed serving.
- Automatic fp16 conversion or precision rewriting at load; operators supply the desired ONNX artifact (including fp16/quantized exports) and validate parity.
- Benchmark-based provider auto-selection. `auto` is deterministic availability resolution, not a repro of CPU vs CUDA timings at boot.
