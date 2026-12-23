# Changelog

All notable changes to `emb` are documented here. The format follows
[Keep a Changelog](https://keepachangelog.com/en/1.1.0/). Releases are tagged
`vMAJOR.MINOR.PATCH`, with a `.preN` suffix for a prerelease. The client gem's
changelog is [gems/emb/CHANGELOG.md](gems/emb/CHANGELOG.md).

## [Unreleased]

### Added

- Per-model execution provider selection: `execution_provider` (`auto` | `cpu` |
  `cuda`), `cuda_device_id`, and CUDA session options across embedding, image,
  and scripted sessions. `auto` resolves CUDA when usable and falls back to CPU
  with a recorded reason; explicit `cuda` fails model load instead of silently
  falling back. Boot logs and `EMB.INFO`/`EMB.STATS` report configured and
  resolved provider, device, reason, and effective tolerance.
- Provider-aware batch determinism: CPU stays byte-exact; CUDA compares with
  `batch_determinism_tolerance` (default `1e-4`, explicit `0` restores
  byte-exactness). Failed probes still degrade to the unbatched path.
- GPU-aware session sizing: CUDA models default unset `workers`,
  `script_workers`, and image session counts to one session and skip CPU
  calibration/policy multiplication; explicit worker counts remain honored.
- Optional `image.onnx` for split text/vision exports (for example SigLIP2
  `text_model.onnx` + `vision_model.onnx`); preprocessing metadata resolves
  beside the image graph and the image branch uses the model's resolved
  provider.
 - CUDA server image (`Dockerfile.cuda`, linux/amd64) built from the pinned
   `Microsoft.ML.OnnxRuntime.Gpu` package and CUDA/cuDNN runtime base, CI build
   coverage (`cuda-image` job), `just docker-cuda`, a guarded
   `scripts/gpu-smoke.sh`, AWS ECS/EKS fixtures under `deploy/aws/`, and
   `docs/aws-gpu-deployment.md` (RESP over TCP; SageMaker endpoints need a
   separate HTTP adapter). Release builds publish `elcuervo/emb:cuda-<version>`
   (and `cuda-latest` on stable releases); `just docker-cuda-save` produces a
   Docker-loadable archive and `just docker-push-cuda` pushes the versioned image.
 - CLI flags `-model-execution-provider`, `-model-cuda-device-id`,
   `-model-batch-determinism-tolerance`, and `-model-image-onnx`.
 - Modal GPU validation and benchmark targets (`bench/gpu/modal_smoke.py`,
   `just bench-gpu-modal`, `just bench-gpu-sweep`) that build `Dockerfile.cuda`
   remotely, verify CUDA `auto`/explicit resolution, architecture inference,
   replies, and batch determinism, and compare CUDA with a same-container CPU
   baseline. A Modal T4 sweep validated the default CUDA configuration (one
   session, batching on, `intra_op_threads` cores−2, `tokenize_workers`
   min(4, cores), ORT default spinning) as best overall; tuning alternatives
   stayed within shared-host noise.

### Changed

- CUDA batches avoid CPU-specific width splits. CUDA sessions disable TF32,
  invalidating older CUDA cache entries, and check wider batches for numerical
  drift at load time. The default tolerance remains `1e-4`.
- Small cached `EMB.MULTI` commands answer hits without scheduling workers.
  Misses still run concurrently within the configured limit, and slots stay in
  request order for both BLOB and VALUES.
- Model fingerprints include `execution_provider`, `cuda_device_id`, effective
  `batch_determinism_tolerance`, `image.onnx` path/content identity, and the
  resolved image preprocessing/output plan (including metadata beside the image
  graph). Changing any of these invalidates a previously persisted cache
  snapshot once.
- `auto` CUDA resolution probes the device with a tiny session and kernel run
  (CPU fallback disabled), so missing runtime libraries, invalid
  `cuda_device_id`, and unsupported GPU compute capabilities fall back to CPU
  instead of failing later at model load; the CUDA image pins CUDA 13.0.2 /
  cuDNN 9 to match ONNX Runtime GPU 1.27.1 (driver R580+).
- `auto` CUDA resolution infers the GPU compute capability automatically and
  reports `arch sm_XX` in the provider resolution reason/boot log. Added a
  guarded real-host CUDA integration test (`TestCUDAExecutionProviderIntegration`)
  covering provider probe/arch inference, session creation, embedding, and
  batch-composition tolerance on the committed plain-emb fixture.
- Release workflow verifies published image architectures with
  `scripts/check-image-platforms.sh` (CPU `linux/amd64,linux/arm64`; CUDA
  `linux/amd64`) and supports manual `workflow_dispatch` image publishing via
  `publish_images`/`image_tag` without moving stable `latest`/`cuda-latest`.
  CUDA remains amd64-only because the official ONNX Runtime GPU Linux NuGet
  package ships only `linux-x64`; documentation now records the supported AWS
  GPU and CPU architectures, release verification steps, and a live-manifest
  architecture comparison with TEI, Infinity, and vLLM (CPU multi-arch parity;
  CUDA amd64 parity; arm64 CUDA gap pending an aarch64 ONNX Runtime GPU build).

### Fixed

- Bound center-crop resize intermediates by `max_image_pixels`; over-cap images
  now fail only their result slot. Concurrent native and scripted image
  preprocessing share a bounded, CPU/memory-derived decode budget, and
  multi-output cache lookups hash each image only once.
- Preserve explicit attention-mask zeros through batch padding, while keeping
  `pad_output: true`'s legacy all-one mask. Flush a token batch before an
  indivisible request would exceed `max_batch_tokens`.
- Cache snapshots retain dirty mutations that race a shard capture; shutdown
  waits for an overlapping save and writes a final snapshot only when needed.
- Cached model graphs repair missing configured tokenizers and graph-recorded
  external weights individually; transfer failures fail model loading without
  replacing the existing graph.
- OTLP exports advance counter and histogram baselines only after successful
  sends, retaining measurements across reported failures; a failure after endpoint
  acceptance can cause overlapping delivery, so exactly-once delivery is not guaranteed.
- Sandbox HTTP admission charges before body decoding, refuses immediately at
  capacity, serializes commands with one default slot, and never replays
  ambiguous writes or lost replies.

## [0.5.0.pre1] - 2026-11-30

### Added

- Release verification: each published tarball must execute and report its tag,
  a `SHA256SUMS` manifest is published, and the amd64 server must report the tag
  from `INFO`.
- `install.sh` verifies the checksum manifest before extraction and fails closed
  on a missing or mismatched one (`EMB_SKIP_VERIFY=1` opts out).

### Changed

- Docker images obtain ONNX Runtime from the official NuGet package, with the
  runtime and tokenizer versions sourced from `.github/versions.env`.
- Linux binaries resolve a co-located `libonnxruntime.so`, and the release build
  sets an `$ORIGIN` runpath, so an extracted tarball runs without loader setup.
- Missing-runtime startup errors name every probed path and the `-ort-lib`
  remedy.

### Fixed

- CI builds the server and DNS images when their inputs change, so a broken
  build fails a pull request instead of a release.
- The reference documentation lists every accepted configuration key, and a
  check fails when a key is added without a documented entry.
- A prerelease tag publishes its version image without moving `latest`, and
  gem publication compares exact versions, so a prerelease no longer masks the
  stable release.

## [0.4.3.pre6]

See the archived change history and `git log` for earlier releases.
