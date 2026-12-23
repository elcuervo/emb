# AWS GPU deployment (CUDA image)

`Dockerfile.cuda` builds a linux/amd64 server image on the pinned NVIDIA
CUDA/cuDNN runtime, with the matching ONNX Runtime GPU package from NuGet.
The image is a RESP service on TCP port `6379` — like the CPU image — and
requires the NVIDIA container runtime/device plugin on the host; the NVIDIA
driver is never bundled.

## Boundary: RESP, not SageMaker

This deployment exposes `emb`'s RESP protocol over TCP (for example through an
AWS Network Load Balancer). It is not an Amazon SageMaker AI managed endpoint:
SageMaker endpoints expect HTTP `/ping` and `/invocations` on port 8080 with a
`serve` entrypoint, which this image does not provide. Serving `emb` behind
SageMaker AI requires a separate HTTP adapter; do not point a SageMaker
endpoint at this image.

The CPU multi-arch image (`Dockerfile`, published as `elcuervo/emb`) remains
available for CPU-only deployments and supports Graviton/arm64 as well as
amd64. The CUDA image is amd64-only: the official
`Microsoft.ML.OnnxRuntime.Gpu.Linux` NuGet package (1.27.1, pinned in
`.github/versions.env`) ships native libraries only for `linux-x64`. AWS
arm64 GPU instances such as `g5g` (Graviton + T4g) are therefore not covered
until an arm64 ONNX Runtime GPU build is available.

## Architecture comparison with peer embedding servers

Live registry manifests for the published images were inspected on 2026-12-17:

| Artifact | `emb` | TEI 1.10 | Infinity v3 3.0 | vLLM `vllm-openai` |
|---|---|---|---|---|
| CPU image | Single `linux/amd64,linux/arm64` manifest list (`elcuervo/emb`) | Separate `cpu-1.10` (amd64) and `cpu-arm64-1.10` (arm64) tags | `cpu-3.0.0` linux/amd64 only; legacy `michaelf34/infinity:latest` is amd64+arm64 | Not the primary artifact |
| CUDA image | `linux/amd64` only (`Dockerfile.cuda`) | `cuda-1.10`, `turing-1.10`, `86-1.10`, `89-1.10`, `hopper-1.10`, `100-1.10` amd64; `121-1.10` arm64 (Blackwell 12.1/DGX Spark); other arm64 builds from source | `nvidia-3.0.0` linux/amd64 only | `latest` and `v0.11.2` linux/amd64,linux/arm64 (both CUDA images) |
| GPU architecture packaging | One image with ORT fatbin SASS (`sm_70/75/80/86/89/90/100/120` strings in the pinned package; tested on T4 `sm_75`) | Separate per-SM tags (`86`, `89`, `hopper`, `100`, `120`, …) | Separate per-SM tags (`turing`, `86`, `89`, `hopper`, `blackwell`, `sm120`) | One image per CUDA release |

**Verdict:** the CPU artifact is right for arm64 and amd64 hosts and is broader
than Infinity v3's amd64-only CPU image. The CUDA artifact is right for every
documented AWS GPU family (`g4dn`, `g5`, `g6`, `p4d`, `p5` — all x86_64) and
matches the mainstream TEI and Infinity v3 GPU images. The remaining gap is
arm64 CUDA: vLLM publishes multi-arch CUDA images and TEI publishes an arm64
`sm_121` image, while this repository cannot publish arm64 CUDA until an
aarch64 ONNX Runtime GPU build exists (the official NuGet package ships only
`linux-x64`). The single CUDA image covers the pinned package's SASS targets
like vLLM; no per-SM image split is needed for the current support matrix.

## Prerequisites

- GPU instance families: EC2 `g4dn` (T4, sm75), `g5` (A10G, sm86), `g6`
  (L4/L40S, sm89), `p4d` (A100, sm80), `p5` (H100, sm90), or Blackwell families
  depending on model size; choose enough VRAM for the loaded graphs (fp16/int8
  exports reduce it). A single image covers the compute capabilities in the
  ONNX Runtime 1.27.1 CUDA 13 package (SASS only, no PTX fallback); `auto`
  infers the GPU compute capability automatically, reports it as `arch sm_XX`
  in the provider reason/boot log, and falls back to CPU when the probe kernel
  cannot run on that GPU. Explicit `cuda` fails model load instead.
- A host NVIDIA driver supporting CUDA 13: R580 or newer for the pinned CUDA
  13.0 runtime (the driver is injected by the NVIDIA container runtime, never
  bundled in the image).
- Approval and quota for GPU instances in the target region.
- On EC2/EKS: the NVIDIA driver, the NVIDIA container toolkit/runtime, and —
  on EKS — the NVIDIA device plugin with the `nvidia.com/gpu` resource.
- On ECS: an EC2 launch type (GPU tasks are not supported on Fargate) with the
  ECS GPU-optimized AMI or an AMI carrying the NVIDIA container runtime.
- Model files and a `config.yaml` on a volume the container can read (`/models`
  and `/etc/emb/config.yaml` below).
- Network/auth: RESP has no authentication unless `password` is set. The EKS
  example creates an internal NLB (`aws-load-balancer-scheme: internal`); keep
  the NLB/instance security groups restricted to trusted clients and mount
  `password` (and TLS `tls_cert`/`tls_key` for untrusted networks) from a
  Kubernetes `Secret` or AWS Secrets Manager rather than a ConfigMap.

## Configuration

Set `execution_provider: auto` (default) to resolve CUDA when the GPU is usable
and fall back to CPU with a logged reason otherwise, or `execution_provider:
cuda` to fail model load loudly when CUDA/device initialization fails. Select a
specific GPU with `cuda_device_id` (default `0`).

```yaml
listen: ":6379"
models:
  siglip2:
    onnx: /models/siglip2/text_model.onnx
    tokenizer: /models/siglip2/tokenizer.json
    output_tensor: text_embeds
    pooling: none
    normalize: true
    dim: 768
    pad_output: true
    execution_provider: auto   # or cuda
    cuda_device_id: 0
    preload: true
    image_preload: true
    batching:
      timeout: 1
    image:
      onnx: /models/siglip2/vision_model.onnx
      preset: siglip
      size: 224
      outputs:
        - name: embedding
          tensor: pooler_output
```

On CUDA, unset `workers` and `script_workers` default to one session per
model, and image sessions default to one; set `workers` explicitly only after
sizing VRAM (each session loads its own GPU weights/context). `cuda_device_id`
selects one GPU per model; for multi-GPU replicas run one process/container per
GPU (restricting visible devices with `--gpus '"device=N"'` or
`NVIDIA_VISIBLE_DEVICES`), or configure separate model entries with distinct
`cuda_device_id`s. CUDA-selected models remain inside the process CPU admission
budget: each run is charged one permit for CPU nodes the CUDA provider falls
back to, while CPU calibration and policy sizing are skipped. Batch determinism
uses `batch_determinism_tolerance` (default
`1e-4` on CUDA, `0` on CPU) and a failed probe still degrades to the unbatched
path. Boot logs report
`execution_provider=<resolved> configured=<configured> device=<id> reason=...`;
`EMB.INFO <model>` and `EMB.STATS` report the resolved provider and tolerance.

Changing `execution_provider`, `cuda_device_id`, `batch_determinism_tolerance`,
or `image.onnx` changes the model fingerprint, so a persisted cache snapshot
tied to the old configuration is rejected once and rebuilt.

### Optional FP32 MiniLM export for CUDA

For `EMB` and `EMB.MULTI`, the FP32 `Xenova/all-MiniLM-L6-v2` model can
return one vector per text instead of transferring every token's hidden
state to the CPU. The exporter fuses the six attention layers and computes
the masked mean on the GPU. `emb` still applies L2 normalization. See the
[throughput and precision comparison](../BENCHMARK.md#fp32-minilm-on-l4-and-t4).

Run once from the repository root inside `nix develop`. The export needs
no GPU. `uv` installs the exporter's Python dependencies in isolation; the
serving image is unchanged. The script checks the source weights and compares
padded and unpadded results before writing a **new** file.

```bash
just download-model
nix shell --inputs-from . nixpkgs#uv -c uv run scripts/minilm_cuda.py \
    models/minilm/model.onnx models/minilm/model_cuda.onnx
```

Mount the new file alongside the original tokenizer and configure a separate
model entry:

```yaml
models:
  minilm-cuda:
    onnx: /models/minilm/model_cuda.onnx
    tokenizer: /models/minilm/tokenizer.json
    output_tensor: sentence_embedding
    pooling: none
    normalize: true
    quantize: "off"
    dim: 384
    max_length: 128
    execution_provider: cuda
```

The export changes floating-point reduction order. It is **not byte-identical**
to the original, even for solo requests. Keep the original graph for existing
byte-exact indexes, token outputs, and scripts using `emb.embed`. Setting a
zero batching tolerance checks a graph against its own solo output; it does
not make different graphs agree.

## Build and push the CUDA image

The release workflow publishes the linux/amd64 CUDA image to Docker Hub as
`elcuervo/emb:cuda-<version>` (for example `elcuervo/emb:cuda-0.5.0`) and
`elcuervo/emb:cuda-latest` for stable releases; prereleases publish only their
versioned `cuda-*` tag. Locally:

```bash
just docker-cuda                      # build elcuervo/emb:cuda-<version> locally
just docker-cuda-save                 # write dist/emb-cuda-<version>.tar (docker save)
just docker-push-cuda                 # build linux/amd64 and push the versioned tag
```

The release workflow verifies every published image manifest with
`scripts/check-image-platforms.sh`: the CPU image must list
`linux/amd64,linux/arm64` and the CUDA image must list only `linux/amd64` (no
arm64 claim). Check a published tag locally with:

```bash
scripts/check-image-platforms.sh elcuervo/emb:0.5.0 linux/amd64,linux/arm64
scripts/check-image-platforms.sh elcuervo/emb:cuda-0.5.0 linux/amd64
```

Maintainers can test the image publishing path from the Release workflow's
`workflow_dispatch` without moving stable channels: set `publish_images: true`
and `image_tag: ci` to push only `elcuervo/emb:ci` and
`elcuervo/emb:cuda-ci`. Publishing requires the repository `DOCKER_PASSWORD`
secret and `DOCKER_USER` variable (default `elcuervo`).

For ECR/private registries, tag and push the locally built image (or use the
workflow's published image as a source):

```bash
VERSION=$(cat VERSION)
aws ecr create-repository --repository-name emb || true
aws ecr get-login-password --region us-east-1 | \
  docker login --username AWS --password-stdin 123456789012.dkr.ecr.us-east-1.amazonaws.com
docker tag "elcuervo/emb:cuda-${VERSION}" \
  "123456789012.dkr.ecr.us-east-1.amazonaws.com/emb:cuda-${VERSION}"
docker push "123456789012.dkr.ecr.us-east-1.amazonaws.com/emb:cuda-${VERSION}"
```

`just docker-cuda-save` creates a Docker-loadable archive for hosts without
registry access; `docker load -i "dist/emb-cuda-${VERSION}.tar"` restores the
image.
Pins live in `.github/versions.env` (`ORT_VERSION`, `TOKENIZERS_VERSION`,
`CUDA_VERSION`, `CUDNN_VERSION`); passing a mismatched build arg fails the
build. ONNX Runtime GPU `1.27.1` links against CUDA 13 (`libcudart.so.13`,
`libcublas.so.13`, `libcufft.so.12`, `libnvrtc.so.13`) and cuDNN 9, so the
shipped pins are `CUDA_VERSION=13.0.2` (matching the CUDA 13.0 build in the
ORT compatibility table, minimum driver R580+) and `CUDNN_VERSION=9`; the
runtime base tag carries that CUDA/cuDNN userspace, and the build verifies the
base provides the requested cuDNN major. The host NVIDIA driver is never
bundled; the NVIDIA container runtime injects `libcuda.so.1` at run time.

### CUDA configuration and measured defaults

CUDA defaults are one session per model (`workers`/`script_workers`/image
sessions), batching on at `1 ms / 32 / 16384`, `intra_op_threads` defaulting to
`cores−2`, `tokenize_workers` to `min(4, cores)`, and ORT default spinning.
A three-round Modal T4 sweep over `intra_op_threads` 1/4/8, `tokenize_workers`
8, spinning off, and batching off found the defaults within shared-host noise
and best overall; turning batching off dropped batch-8 throughput from ~4.7k
to ~0.85k texts/s and concurrent-16 from ~6.2k to ~0.89k req/s. The selected
`auto` provider resolved CUDA on `sm_75` and passed the batch-determinism probe.
See [BENCHMARK.md](../BENCHMARK.md#cuda-gpu-modal-t4) for the full table and
reproduction; explicit overrides remain available for dedicated hosts.

## EC2 (single GPU host)

On an EC2 GPU instance (for example `g4dn.xlarge` for T4/`sm_75` or
`g5.xlarge` for A10G/`sm_86`) with the NVIDIA driver R580+ and NVIDIA container
toolkit installed, run the published image directly:

```bash
docker run --rm --gpus all -p 6379:6379 \
  -v /srv/emb/models:/models:ro \
  -v /srv/emb/config.yaml:/etc/emb/config.yaml:ro \
  elcuervo/emb:cuda-0.5.0
```

Restrict the instance security group to trusted clients (or put the instance
behind a private NLB), and enable `password` plus `tls_cert`/`tls_key` in the
mounted config if traffic crosses an untrusted network. The container listens
on RESP TCP 6379 only; there is no HTTP `/ping` or `/invocations` endpoint.

## ECS (EC2 GPU capacity)

Use `deploy/aws/ecs-task-definition.json` as a starting point. It requests one
`GPU` resource, mounts `/models` and `/etc/emb` from EFS, exposes TCP 6379,
and health-checks through `/usr/local/bin/emb-healthcheck`, which sends a RESP
`PING` over plaintext or TLS (no HTTP endpoint; `PING` is authentication-exempt).

Create a target group with the `tcp` protocol on port 6379 and attach it to a
Network Load Balancer (NLB) listener; the ECS service registers tasks in that
target group. The NLB health check is TCP, and the container health check runs
the RESP `PING` above. For a ready check that reflects model readiness, watch
the server's readiness (`EMB.READY` / `EMB.MODELS`) rather than only the port.
The example uses `networkMode: host`; restrict the instance/security group to
the NLB only and enable `password`/TLS in the mounted config (or move to
`awsvpc` with restricted ingress) before exposing the service. The shipped
image healthcheck and ECS/EKS probes use `/usr/local/bin/emb-healthcheck`,
which tries plaintext and then TLS on loopback, so they work with TLS enabled;
for TLS client connections use `--tls --cacert <trusted-ca>` and authenticate
after `PING`.

## EKS (GPU node group)

Use `deploy/aws/eks-gpu.yaml` as a starting point. The Deployment requests
`nvidia.com/gpu: 1`, mounts model storage at `/models` and a ConfigMap at
`/etc/emb`, and its startup/readiness/liveness probes run
`/usr/local/bin/emb-healthcheck` (plaintext or TLS RESP `PING`; the startup
probe gives synchronous model preload time to finish before liveness restarts
the container). The model PVC uses `ReadWriteMany` with a read-only mount, the
mode EFS CSI dynamic provisioning supports. The Service is a `LoadBalancer`
annotated as an internal NLB on TCP 6379 (both the modern
`aws-load-balancer-scheme: internal` and legacy `aws-load-balancer-internal:
"true"` annotations are set so either controller keeps it private); verify the
created load balancer scheme and security groups before admitting traffic.
Install the NVIDIA device plugin on the GPU node group and use an amd64 node
pool. Publish each model generation (graph, external sidecars, preprocessing
metadata) as an immutable directory and keep the previous generation until
replicas drain; do not overwrite live graph files in place, and discard a
snapshot or restart without cache restore if a generation changed underneath it.

## Health and readiness

There is no HTTP `/ping` or `/invocations` endpoint. Health checks are RESP
`PING` (or an ECS/NLB TCP check on 6379). A `PONG` proves the listener is up;
`EMB.INFO <model>` reports `execution_provider_resolved` (`pending`, `cpu`, or
`cuda`) and `batch_determinism_tolerance` once the model is loaded. Use
`preload: true` (and `image_preload: true` for image models) so readiness
reflects loaded models rather than a first request paying model load.

## GPU runtime smoke test

CI builds the CUDA image but has no GPU, so driver initialization is not
covered there. On a GPU host run:

```bash
scripts/gpu-smoke.sh <image> <model-dir> <config-file> <model-name>
```

The script is guarded by Docker's NVIDIA runtime and `--gpus all`, starts the
image, waits for `PING`, runs a fresh uncached `EMB ... VALUES` request and
checks the returned vector length matches the model's `dim`, then asserts
`EMB.INFO` reports `execution_provider_resolved: cuda` (override with
`EXPECT_PROVIDER=cpu` to smoke an explicit CPU configuration). For a
password-protected or TLS-enabled configuration, set
`EMB_SMOKE_PASSWORD=<password>`, `EMB_SMOKE_TLS=1`, and optionally
`EMB_SMOKE_TLS_CACERT=<ca-file>`; the script authenticates its non-`PING`
commands and uses TLS for every client connection.

For a one-off cloud check without provisioning AWS or a Docker GPU host,
`just bench-gpu-modal [T4|L4|...]` builds `Dockerfile.cuda` on Modal and runs the
real binary against `models/minilm`. Both `nix develop` and `nix develop
.#server` include the Modal CLI. Authenticate once with `modal token new`
using an account with a payment method for GPU functions. The smoke test
validates provider resolution, architecture inference, reply shape, and batch
determinism, then reports rough sequential, batched, and concurrent timings
for CUDA against a same-container CPU baseline. `just bench-gpu-sweep T4 3 500`
runs the interleaved configuration sweep (including the `auto` provider arm);
both targets use the real CUDA image directly and do not exercise the
Docker/NVIDIA container runtime or the AWS deployment wrapper.

For a code-level GPU check, run the guarded integration test on a GPU host or
GPU CI runner:

```bash
go test ./internal/registry/ -run TestCUDAExecutionProviderIntegration -v -count=1
```

It skips when CUDA cannot initialize, and on a GPU host exercises the real
provider probe/arch inference, session creation, embedding run, load-time
batch-determinism probe, and solo-vs-batched tolerance using the committed
`testdata/plain-emb` fixture.
