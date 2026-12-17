<a href="https://emb.is">
  <picture>
    <source media="(prefers-color-scheme: dark)" srcset="assets/emb-wordmark-dark.svg">
    <source media="(prefers-color-scheme: light)" srcset="assets/emb-wordmark-light.svg">
    <img alt="emb — bytes in. vectors out." src="assets/emb-wordmark-light.svg" width="270" height="115">
  </picture>
</a>

An inference server for embedding with scripting.

[![GitHub Release](https://img.shields.io/github/v/release/elcuervo/emb?logo=github&color=blue)](https://github.com/elcuervo/emb/releases)
[![Docker Hub](https://img.shields.io/docker/v/elcuervo/emb?logo=docker&color=blue&label=docker)](https://hub.docker.com/r/elcuervo/emb)
[![emb gem](https://img.shields.io/gem/v/emb?logo=rubygems&color=red&label=emb)](https://rubygems.org/gems/emb)
[![emb-server gem](https://img.shields.io/gem/v/emb-server?logo=rubygems&color=red&label=emb-server)](https://rubygems.org/gems/emb-server)

## Quick start

```bash
curl -fsSL https://github.com/elcuervo/emb/raw/main/install.sh | sh

# Download a model from HuggingFace and serve on :6379
emb -model-repo Xenova/all-MiniLM-L6-v2
```

With no `-model` flag, the model is named `model`. In another terminal:

```bash
redis-cli EMB.READY
# OK

redis-cli EMB.MODELS
# 1) 1) "model"  2) (integer) 384  3) "ready"

redis-cli EMB model "hello world"
# raw float32 bytes: 384 values x 4 bytes

redis-cli -3 EMB model VALUES "hello world"
# dtype FLOAT / shape [1 384] / values [-0.1974, 0.1776, ...]
```

`BLOB` is the default reply: little-endian float32 bytes in a bulk string.
`VALUES` asks for a self-describing decimal envelope instead. `HELLO 3` (or
`redis-cli -3`) types the numbers as doubles; `VALUES` works under RESP2 too.

Password and a named model:

```bash
emb -model minilm -model-repo Xenova/all-MiniLM-L6-v2 -password "hunter2"
redis-cli -a hunter2 EMB minilm "hello world"
```

Ruby, Python and Go recipes are in [Clients](docs/clients.md).

## What it does

- **Text embeddings** — `EMB` / `EMB.MULTI`, batched when the graph is
  batch-deterministic (1 ms window, 32 rows, 16384 tokens by default; a
  dynamic-quantized int8 graph falls back to one-row runs). An in-process cache
  exists but is off unless configured.
- **Image embeddings** — `EMB.IMG` / `EMB.IMGMULTI` take raw JPEG, PNG, GIF or
  WebP bytes, preprocess them server-side, and reply with a map keyed by output
  name, so one model can serve a pooled vector and a patch grid from one
  inference. [Image models](docs/image-models.md).
- **Scripted decisions** — `EMB.EVAL` / `EMB.EVSHA` run sandboxed Lua around the
  same inference call: pooling, similarity, or a full decision loop. The Laya
  presets answer typed questions in one forward pass. [Scripting](docs/scripting.md).
- **Redis-native operations** — `INFO`, `CONFIG GET`/`SET`, `EMB.READY`,
  `EMB.STATS`, `MONITOR`, and Redis shutdown semantics. The same tarball carries
  `emb-top` (terminal dashboard), `emb-stress` (fleet load) and `emb-sidekick`
  (read-only web monitor).
- **Any client** — RESP2 by default, RESP3 via `HELLO 3`; the reply is ordinary
  RESP, so no SDK sits between you and the model.

Configuration is YAML via `-config` or the same settings as flags. Model names
come from the YAML key or `-model`; `model_repo` downloads, `onnx` +
`tokenizer` mount local files, and `image:` / `scripts:` enable those paths:

```yaml
listen: ":6379"
models:
  minilm:
    model_repo: Xenova/all-MiniLM-L6-v2
```

See [Configuration](docs/configuration.md) for batching, cache, snapshots,
CPU budget, limits and every model option.

## Commands

| Family | Commands |
|---|---|
| Embed | `EMB`, `EMB.MULTI` |
| Images | `EMB.IMG`, `EMB.IMGMULTI` |
| Inspect | `EMB.MODELS`, `EMB.INFO`, `EMB.STATS`, `MONITOR`, `EMB.READY` |
| Script | `EMB.EVAL`, `EMB.EVSHA`, `EMB.SCRIPT` |
| Admin | `INFO`, `CONFIG`, `EMB.CACHE.FLUSH`, `EMB.SAVE`, `EMB.HELP`, `SHUTDOWN`, `AUTH`, `HELLO`, `PING`, `CLIENT` |

Grammar, reply formats, image options and RESP3 differences are in
[Commands](docs/commands.md); the machine-readable contract is
[commands.json](commands.json).

## Operations

`EMB.READY` answers `+OK` or a reason (`loading`, `draining`, `no models`).
`EMB.STATS` and `MONITOR` cover capacity and recent requests; `emb-top` reads
them for one node or a DNS-discovered fleet, `emb-stress` drives that fleet, and
`emb-sidekick` serves a sampled read-only view at `http://127.0.0.1:8080`:

```bash
emb-sidekick -node 127.0.0.1:6379
```

Shutdown follows Redis: `SHUTDOWN` blocks its caller and replies nothing;
`SHUTDOWN ABORT` releases blocked callers. The default grace is `0`, so clients
stop immediately; without a password only loopback clients may call it. Details
in [Operations](docs/operations.md#shutdown) and
[Configuration](docs/configuration.md#shutdown).

## Laya decision models

[Laya](https://github.com/NandhaKishorM/laya) is a multilingual,
non-autoregressive decision engine: typed `choice` / `score` / `noul` decisions
over any state in one forward pass, with calibrated probabilities. Serve one of
its ONNX checkpoints as a scripted model:

```yaml
models:
  laya:
    model_repo: codenamev/laya-onnx
    model_subfolder: english
    script_preload: true
    scripts:
      - path: ./scripts/laya.lua
        config: {max_len: 512, head_max_len: 192}
```

```bash
EMBSHA=$(redis-cli EMB.SCRIPT LOAD laya "$(cat scripts/laya.lua)")
redis-cli EMB.EVSHA laya "$EMBSHA" 1 '"hello"' \
  '{"department": {"type": "choice", "instructions": "which team", "criteria": {"billing": "invoices", "technical": "bugs", "other": null}}}'
```

Every question is answered in one pass; the reply carries one answer per
question id and `usage.input_tokens` / `usage.inference_ms`. Checkpoint
envelopes, int8 mounting, language routing, the wire contract and two decision
loops are in [Laya decision models](docs/laya.md).

## Install options

The installer defaults to `/usr/local/bin`; point it elsewhere with
`EMB_INSTALL_DIR` (and use `sudo` when the target is root-owned):

```bash
curl -fsSL https://github.com/elcuervo/emb/raw/main/install.sh | EMB_INSTALL_DIR=~/.local/bin sh
```

It verifies the release's `SHA256SUMS` manifest before extraction and refuses a
release that has none; `EMB_SKIP_VERIFY=1` opts out. Release tarballs bundle ONNX
Runtime beside the binary. For a system install, pass `-ort-lib /path/to/lib`,
or set `LD_LIBRARY_PATH` (Linux) / `DYLD_LIBRARY_PATH` (macOS).

Docker needs a mounted config — the image entrypoint is
`emb -config /etc/emb/config.yaml` and that file has no models:

```bash
docker run -v ./models:/models elcuervo/emb -config /models/config.yaml
```

The CPU multi-arch image (`Dockerfile`) is published as `elcuervo/emb` (including
`latest`). For NVIDIA GPU hosts, the linux/amd64 CUDA image is built with the
pinned CUDA 13/cuDNN 9 runtime and ONNX Runtime GPU package:

```bash
# Published by the release workflow as elcuervo/emb:cuda-<version> (and
# cuda-latest on stable releases)
docker run --gpus all -v ./models:/models \
  elcuervo/emb:cuda-0.5.0 -config /models/config.yaml

# Local build, Docker archive, or push to your registry
just docker-cuda
just docker-cuda-save                 # dist/emb-cuda-<version>.tar
just docker-push-cuda
```

The CUDA image is linux/amd64 only because the official ONNX Runtime GPU Linux
NuGet package ships only `linux-x64`; the CPU image remains amd64+arm64. The
release workflow verifies both image manifests (`scripts/check-image-platforms.sh`)
and supports a manual `workflow_dispatch` image test publish via
`publish_images`/`image_tag`; see
[docs/operations.md](docs/operations.md#docker-release-images-and-architectures).

| Image/artifact | `emb` | TEI 1.10 | Infinity v3 | vLLM `vllm-openai` |
|---|---|---|---|---|
| CPU | Single `linux/amd64,linux/arm64` image | Separate amd64 + arm64 tags | v3 `cpu-3.0.0` amd64 only | Not the primary artifact |
| CUDA | `linux/amd64` only | amd64 per-SM tags; `121-1.10` arm64 (sm_121) | `nvidia-3.0.0` amd64 only | `linux/amd64,linux/arm64` multi-arch CUDA |
| GPU packaging | One image, sm_70–sm_120 ORT SASS; tested T4 sm_75 | Per-SM images | Per-SM tags | One image per CUDA release |

The CPU artifacts match or exceed peer coverage. CUDA amd64 covers all
documented AWS GPU instance families and matches TEI/Infinity mainstream GPU
tags. Arm64 CUDA remains the gap versus vLLM and TEI's arm64 sm_121 image until
an aarch64 ONNX Runtime GPU build is available. Full registry-inspected
comparison (2026-12-17):
[docs/aws-gpu-deployment.md#architecture-comparison-with-peer-embedding-servers](docs/aws-gpu-deployment.md#architecture-comparison-with-peer-embedding-servers).

The image requires the host NVIDIA driver (R580+ for CUDA 13) and container
runtime; the driver is never bundled. See
[AWS GPU deployment](docs/aws-gpu-deployment.md) for ECR/ECS/EKS/EC2 usage,
RESP/TCP health checks, multi-GPU guidance, and configuration. GPU measurements
are in [BENCHMARK.md](BENCHMARK.md#cuda-gpu-modal-t4); on a Modal Tesla T4 with
`Xenova/all-MiniLM-L6-v2` fp32 (`dim 384`, batching on), CUDA measured ~2.8×
sequential, ~4.2× at concurrency 4, and ~6.7× concurrent-16 throughput over
the same-container 17-vCPU CPU baseline. Those shared-host numbers are
first-look comparisons, not a qualified reference host. `just bench-gpu-modal`
runs the CUDA smoke and CPU comparison on Modal; `just bench-gpu-sweep` runs
the configuration sweep.

The `emb` gem is the Ruby client; the `emb-server` gem ships the server binaries
(`emb`, `emb-top`, `emb-stress`). `emb-sidekick` comes from the release archive
or `just build`.

## Development

Everything runs inside the Nix dev shell, which provides Go, ONNX Runtime,
golangci-lint and the CGo configuration:

```bash
nix develop
```

```bash
just format          # gofmt + goimports
just lint            # golangci-lint + go vet
just test            # Run tests
just build           # emb, emb-top, emb-stress, emb-sidekick
just dev             # Build and run the server
just download-model  # Download a model from HuggingFace
```

Model download, coverage gate, verification harness and CI rules are in
[Testing](docs/testing.md); measured numbers and their provenance are in
[BENCHMARK.md](BENCHMARK.md) and
[Performance validation](docs/performance-validation.md).

## Documentation

| Document | What's in it |
|---|---|
| [Commands](docs/commands.md) | Every command, `BLOB` / `VALUES`, RESP3, image replies |
| [Configuration](docs/configuration.md) | Config file, model options, images, batching, cache, CPU budget |
| [Image models](docs/image-models.md) | The DINOv3 catalog, ONNX dialects, named outputs, presets |
| [AWS GPU deployment](docs/aws-gpu-deployment.md) | CUDA image, ECS/EKS/EC2 GPU fixtures, RESP TCP/NLB exposure, smoke checks |
| [Scripting](docs/scripting.md) | Lua `EMB.EVAL` / `EMB.EVSHA` surface and examples |
| [Operations](docs/operations.md) | Health, limits, observability, `emb-top`, `emb-sidekick`, load testing |
| [Clients](docs/clients.md) | Ruby, Python and Go recipes |
| [Laya decision models](docs/laya.md) | Checkpoints, mounting, wire contract, decision loops |
| [The DNS zone](docs/dns.md) | `dns.emb.is`: emoji query grammar, `TXT` replies, deployment |
| [Testing](docs/testing.md) | Coverage gate, harness, fixtures, CI contract |
| [BENCHMARK.md](BENCHMARK.md) | Measured throughput and latency, reproduction steps |
| [examples/scripts/](examples/scripts/) | Maintained and illustrative Lua scripts |
| [gems/emb](gems/emb/) · [gems/emb-server](gems/emb-server/) | Ruby client and server distribution |
| [Website](https://emb.is) · [CHANGELOG.md](CHANGELOG.md) | Product site and release notes |

## License

MIT — see [LICENSE](LICENSE).
