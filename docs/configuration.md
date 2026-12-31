# Configuration

Server settings live in a YAML file (`-config config.yaml`) or inline flags.

- [Full example](#full-example)
- [Model options](#model-options)
- [Image models and preprocessing parity](#image-models-and-preprocessing-parity)
- [Preloading scripts](#preloading-scripts)
- [Batching](#batching)
- [Caching](#caching)
- [Persistent cache snapshots](#persistent-cache-snapshots)
- [Shutdown](#shutdown)

## Full example

```yaml
listen: ":6379"
cpu_budget: auto              # process-local ORT budget; use off for legacy sizing
# cpu_reserve: 1               # auto budget only; default reserve is 2/1/0 by CPU tier
# calibrate: true              # briefly benchmark automatic model layouts at load

# password: "hunter2"
# tls_cert: /etc/emb/cert.pem
# tls_key:  /etc/emb/key.pem
# cache: "auto"   # or "1GB", "256MB", "25%". Empty = disabled
# cache_file: /var/lib/emb/cache.embcache
# cache_load: true
# cache_save: 5m
# cache_save_on_shutdown: true
# cache_restore_limit: auto
# cache_restore_reserve: 10%
# cache_save_rate_limit: 100MB/s
# idle_timeout: 15m, max_connections: 100, max_concurrent_requests: 32
# shutdown_timeout: 0           # grace period in seconds while clients are connected (0 = stop at once)
# shutdown_on_sigterm: default  # default|save|nosave|now|force
# shutdown_on_sigint: default   # default|save|nosave|now|force
# admission_timeout: 10s        # how long a command may wait for CPU admission (0 = unbounded)
# max_command_bytes: 64MB       # max buffered bytes per command (0 = unlimited)
# max_images: 4096              # images per EMB.IMG/EMB.IMGMULTI (0 = unlimited)
# max_image_bytes: 32MB         # per-image byte cap (0 = unlimited)
# max_image_pixels: 33554432    # decoded pixels per image, header-checked (0 = unlimited)

# telemetry:                     # OTLP/HTTP metrics export; disabled unless an endpoint is set
#   endpoint: http://localhost:4318
#   interval: 30s
#   service_name: emb
#   host: emb-1
#   headers:
#     - "dd-api-key=..."
#   attributes:
#     deployment.environment: prod

models:
  minilm:
    onnx: ./models/minilm/model.onnx

  # Pre-pooled siglip2 text encoder (int8 used in production). The graph
  # exports its final embedding as "text_embeds" (768-dim); if you configure
  # an output tensor name that is not in the graph, the server falls back to
  # the detected output and logs which name it auto-selected.
  siglip2:
    onnx: ./models/siglip2/text_model_int8.onnx
    tokenizer: ./models/siglip2/tokenizer.json
    output_tensor: text_embeds
    pooling: none
    normalize: true
    dim: 768
    max_length: 64
    pad_output: true   # graph has a fixed [batch, 64] input; pad to max_length

  # Custom e5 export with pooling + output layers baked into the graph (2D
  # pooled output, already normalized), served with no server-side arithmetic:
  # pooling: none + normalize: false is a pure buffer export.
  e5:
    onnx: ./models/e5/model.onnx
    tokenizer: ./models/e5/tokenizer.json
    output_tensor: pooled_sentence_embeddings_debiased_normalized
    pooling: none
    normalize: false

  # WARNING: the stock HuggingFace export intfloat/e5-small-v2 (and similar)
  # outputs a 3D last_hidden_state. It must NOT be configured with
  # pooling: none — that would slice a 3D buffer (correct only at batch=1).
  # Use pooling: mean (auto-detected) or a pre-pooled 2D export instead.

  # Dual-encoder vision export (CLIP/SigLIP): text EMB and image EMB.IMG share
  # one embedding space. The image: block enables EMB.IMG; omitted fields are
  # auto-detected from the ONNX graph and preprocessor_config.json.
  clip:
    onnx: ./models/clip/model.onnx
    tokenizer: ./models/clip/tokenizer.json
    output_tensor: text_embeds        # text branch output
    pooling: none
    normalize: true
    dim: 512
    execution_provider: auto          # auto | cpu | cuda
    cuda_device_id: 0
    image:
      # onnx: ./models/clip/vision_model.onnx  # optional separate image graph
      input: pixel_values             # image branch input tensor
      size: 224                       # square input edge
      preset: clip                    # clip | siglip | imagenet | dinov3
      outputs:                        # every product the image branch serves
        - name: embedding             # reply key (unique, no default)
          tensor: image_embeds        # graph output (dim must match dim)
      # Every preprocessing field is optional and falls back in this order:
      # explicit -> preprocessor_config.json -> preset -> graph -> default.
      # crop: center                  # none | center
      # resample: bicubic             # nearest | bilinear | bicubic | lanczos
      # rescale: 0.00392156862745098  # 1/255
      # mean: [0.48145466, 0.4578275, 0.40821073]
      # std:  [0.26862954, 0.26130258, 0.27577711]
    image_preload: true

  # DINOv3: one pooled vector and a patch grid from one inference per image.
  # `start`/`grid` come from the export's own config.json when it ships one.
  dinov3:
    onnx: ./models/dinov3-vits16/model.onnx
    normalize: true
    image:
      preset: dinov3
      input: pixel_values
      size: 224
      outputs:
        - {name: embedding, tensor: pooler_output}
        - {name: patches, tensor: last_hidden_state, select: tokens}
```

## Server options

| Field | Default | Description |
|-------|---------|-------------|
| `listen` | `:6379` | RESP listen address |
| `password` | none | RESP `AUTH` password; empty disables authentication |
| `tls_cert` | none | TLS certificate path; with `tls_key`, serves RESP over TLS |
| `tls_key` | none | TLS private-key path |
| `models` | `{}` | Map of model name to [model options](#model-options) |
| `cache` | empty (disabled) | Cache byte budget: `auto`, a size (`1GB`, `256MB`), or a percentage of host RAM |
| `cpu_budget` | `auto` | Process-wide intra-op token budget: `auto`, `off`, or a positive integer (see [Thread budget](#thread-budget)) |
| `cpu_reserve` | tier default (`2`/`1`/`0`) | Tokens withheld from the automatic budget |
| `calibrate` | `true` | Briefly benchmark each automatic model layout at load |
| `idle_timeout` | `15m` | Close connections idle this long; `0` disables reaping |
| `max_connections` | `0` (unlimited) | Refuse new connections beyond the cap |
| `max_concurrent_requests` | `0` (unlimited) | Answer `EMB`/`EMB.MULTI` with a busy error beyond the cap |
| `admission_timeout` | `10s` | Longest an inference command may wait for CPU admission; `0` is unbounded |
| `max_texts` | `4096` | Texts per `EMB` command; overflow reply slots are null; `0` is unlimited |
| `max_pairs` | `4096` | Pairs per `EMB.MULTI` command; overflow reply slots are null; `0` is unlimited |
| `max_images` | `4096` | Images per `EMB.IMG`/`EMB.IMGMULTI`; overflow reply slots are null; `0` is unlimited |
| `max_command_bytes` | `64MB` | Buffered bytes per command; refused before decode; `0` is unlimited |
| `max_image_bytes` | `32MB` | Per-image byte cap; `0` is unlimited |
| `max_image_pixels` | `33554432` | Decoded source pixels checked from the header and every resized intermediate; an over-cap image fails only its result slot; `0` disables the pixel caps |
| `telemetry` | disabled unless an endpoint is set | OTLP/HTTP metrics block (see [Telemetry](#telemetry-opentelemetry)) |

Image decoding also uses a process-wide weighted budget derived from effective
CPU and memory limits. Native commands and scripted preprocessing share it;
single-image oversize work runs alone. Waiters respect the request context, and
the queue is finite even when `admission_timeout: 0`.

## Model options

| Field | Default | Description |
|-------|---------|-------------|
| `weight` | `1` | Relative share used to split the process inference budget between configured models |
| `onnx` | — | Path to ONNX model file |
| `tokenizer` | `<model-dir>/tokenizer.json` | Path to HuggingFace tokenizer JSON |
| `model_repo` | — | HuggingFace repo (downloads ONNX + required tokenizer and graph-recorded external weights; cached repairs use the repository's current `main` and do not verify the cached graph revision) |
| `onnx_file` | `model.onnx` | File inside `model_repo` to fetch when the export has several graphs or a non-conventional name (e.g. `onnx/text_model_quantized.onnx`) |
| `tokenizer_repo` | `model_repo` | Repository the tokenizer comes from when it differs from `model_repo` (an ONNX-only export ships none) |
| `model_subfolder` | — | Folder inside `model_repo` for repositories that publish several checkpoints |
| `dim` | auto-detected | Embedding dimension |
| `max_length` | auto-detected (or 512) | Max token sequence length |
| `pooling` | auto-detected | `mean` (3D output), `cls` (first token) or `none` (2D pre-pooled) |
| `normalize` | `false` | L2-normalize the output |
| `quantize` | `auto` | Weight precision. `auto` prefers a pre-quantized artifact beside `onnx` when the directory has one and falls back to fp32 otherwise; `on` requires one (load fails without it); `off` keeps fp32. Accepted names, in priority order: `onnx/model_quantized.onnx`, `model_quantized.onnx`, `onnx/quantized/model.onnx`, `model_int8.onnx`, `onnx/model_int8.onnx` — the same names a `model_repo` download resolves. Boot names the resolved file, so a fallback to fp32 is visible rather than silent, and `EMB.INFO` reports `quantization` and `model_bytes` |
| `output_tensor` | auto-detected | ONNX output tensor name |
| `preload` | `false` | Decide the model's layout at startup instead of on first use. A lazy (default) model answers the first requests after a cold start with `ERR not ready: model "x" is initializing` while it lays out in the background; `preload: true` moves that work to boot, where readiness waits for it |
| `pad_output` | `false` | Pad sequences to `max_length`; legacy `true` mode supplies an all-one attention mask, including padded positions, while ordinary batches preserve the tokenizer's explicit mask |
| `workers` | `1` on CUDA; calibrated when unset with `cpu_budget: auto`; legacy auto-tuning with `off` | Embedding sessions for the unbatched path; explicit values remain honored. On CUDA unset defaults to one session to avoid multiplying GPU contexts |
| `script_workers` | `1` on CUDA, `1` with `cpu_budget: auto`; legacy auto-tuning with `off` | Named-tensor sessions for scripted models (`EMB.EVAL`/`EMB.EVSHA`); explicit values remain honored |
| `script_callers_per_session` | `4` | Concurrent evaluations allowed per scripted session (the analyzed sweet spot). ORT sessions are safe for concurrent `Run`, so a lone scripted model is not serialized behind one session. `0`/absent = 4; set `1` to serialize |
| `allow_spinning` | off for embedding/image under automatic budgeting; ORT default otherwise | Maps to ORT `session.intra_op.allow_spinning`; explicit values remain honored. CUDA uses the ORT default (true) unless explicitly set to false |
| `autotune` | `auto` | `auto`/`callers` enable the runtime concurrency controller; `off` fixes concurrency at the configured value. Applies to scripted sessions |
| `capacity` | `auto` | Creation-time layout: `auto` (derived layout plus runtime adaptation), `latency` (spinning on, one caller per session), or `throughput` (spinning off, shared sessions) |
| `intra_op_threads` | `cores−2` on CUDA and with `cpu_budget: off`; calibrated when unset with `cpu_budget: auto` | ONNX intra-op threads per session. An explicit value is honored; runs wider than the process budget are admitted alone |
| `inter_op_threads` | ORT default | ONNX inter-op threads; only used when `execution_mode` is `parallel` |
| `execution_mode` | `sequential` | ORT execution mode: `sequential` (right for mostly-serial encoder graphs) or `parallel` |
| `execution_provider` | `auto` | ONNX Runtime execution provider: `auto` (resolve CUDA when usable, else CPU), `cpu`, or `cuda`. Explicit `cuda` fails model load when CUDA/device initialization fails instead of silently falling back |
| `cuda_device_id` | `0` | CUDA device id used when the resolved provider is `cuda`; must be non-negative |
| `batch_determinism_tolerance` | `1e-4` on CUDA, `0` on CPU | Per-element absolute tolerance when comparing embeddings across batch compositions on a non-CPU provider. CPU always compares byte-exact (`0`); an explicit `0` restores byte-exact comparison on CUDA too |
| `script_preload` | `false` | Warm the scripted session and tokenizer at load time instead of on first `EMB.EVAL` |
| `scripts` | `[]` | List of file paths to Lua scripts to preload at boot. Relative paths resolve against the config file's directory; absolute paths are used as-is. Invalid scripts (bad syntax, missing file, oversized) fail startup |
| `image` | — | Image block (enables `EMB.IMG`): `onnx`, `input`, `size`, `preset`, `crop`, `resample`, `rescale`, `mean`, `std`, `outputs`; see [Image models](#image-models-and-preprocessing-parity) |
| `image_preload` | `false` | Warm the image named-session pool at startup instead of on first `EMB.IMG` |
| `batching` | `{timeout: 1, max_batch: 32, max_batch_tokens: 16384}` | Smart batching settings. **Enabled by default** (1 ms window) for every model; set `timeout: 0` to use the worker pool. With batching on, `tokenize_workers` defaults to `min(4, cores)` and the token budget auto-applies. Batching is batch-determinism gated automatically (no flag): dynamic-quantized int8 graphs degrade to the worker pool at load (see *Batch determinism*) |

### Execution providers

Each model resolves one execution provider at load time from
`execution_provider` and `cuda_device_id`:

- `cpu` always resolves to CPU.
- `cuda` probes CUDA for `cuda_device_id` and fails model load, naming the
  provider, device id, and underlying CUDA error, when unavailable.
- `auto` (default) resolves to CUDA when a CUDA provider and device can be
  initialized, otherwise CPU with the failure recorded as the reason. It does
  not benchmark providers.

The CUDA probe opens a tiny session with CPU fallback disabled and runs one
Add kernel on `cuda_device_id`, proving device initialization, CUDA/cuDNN
runtime compatibility, and GPU architecture coverage (the CUDA 13 packages ship
SASS with no PTX fallback). When CUDA resolves, the compute capability is
inferred automatically from the CUDA driver and appended to the resolution
reason as `arch sm_XX` (for example `arch sm_86`); no per-architecture image or
build selection is required. An unsupported GPU compute capability fails the
probe, so `auto` falls back to CPU with that error and explicit `cuda` fails
model load.

The resolved provider applies to every session of the model (embedding,
scripted named sessions, and image sessions). CUDA sessions disable TensorFloat-32
(TF32) to keep FP32 batch drift within tolerance. This may reduce throughput on
GPUs with TF32 acceleration and change vectors compared with earlier CUDA builds.
Previously saved CUDA cache entries are invalidated; CPU snapshots are unaffected.
Boot logs a greppable line per model:

```text
execution_provider=cuda configured=auto device=0 reason="cuda available on device 0 (arch sm_86)"
```

`EMB.INFO <model>` reports `execution_provider` (configured),
`execution_provider_resolved` (`cpu`, `cuda`, or `pending` before a lazy model
is loaded), `execution_provider_reason`, `cuda_device_id`, and
`batch_determinism_tolerance`. `EMB.STATS` reports the resolved provider and
effective tolerance per loaded model. Equivalent CLI flags are
`-model-execution-provider`, `-model-cuda-device-id`,
`-model-batch-determinism-tolerance`, `-model-image-onnx`, and a repeatable
`-model-image-output NAME=TENSOR` (for example `-model-image-output
embedding=pooler_output`) for declaring each image output.

When the resolved provider is CUDA, unset `workers`, `script_workers`, and
image session counts default to one session per model; CPU calibration, CPU
policy multiplication, and CPU spinning heuristics are skipped, while explicit
worker counts remain authoritative. Size explicit worker counts against VRAM:
each session loads its own copy of the model's GPU weights/context. CUDA
sessions remain inside the process CPU admission gate: each run is charged one
`cpu_budget` permit for CPU nodes the CUDA provider falls back to, while
CPU-derived calibration, policy multiplication, and spinning heuristics stay
skipped for GPU sizing.

The default CUDA configuration — one session, batching on at `1 ms / 32 /
16384`, `intra_op_threads` defaulting to `cores−2`, `tokenize_workers` to
`min(4, cores)`, and ORT default spinning — was sweep-tested on a Modal Tesla T4
against `intra_op_threads` 1/4/8, `tokenize_workers` 8, spinning off, and larger
batch limits. The alternatives did not improve all workloads together beyond
shared-host noise, so the defaults are retained; see
[BENCHMARK.md](../BENCHMARK.md#cuda-gpu-modal-t4) and `just bench-gpu-sweep` for
the full table and reproduction steps. Use explicit overrides when tuning a
dedicated GPU host.

Including `execution_provider`, `cuda_device_id`,
`batch_determinism_tolerance`, or `image.onnx` (and the graph's external
initializer sidecars) in the model fingerprint means changing any of them
invalidates a persisted cache snapshot once (outputs can differ across
providers/tolerances) and the snapshot is rebuilt. The `auto` decision is
resolved and pinned once per model, so the fingerprint that admits cached
entries always matches the provider later used for inference.

### Split text/vision graphs (SigLIP2)

A dual-encoder model can point its image branch at a separate vision graph
while text keeps using `onnx`:

```yaml
models:
  siglip2:
    onnx: ./models/siglip2/text_model.onnx
    tokenizer: ./models/siglip2/tokenizer.json
    output_tensor: text_embeds
    pooling: none
    normalize: true
    dim: 768
    pad_output: true
    execution_provider: auto
    image:
      onnx: ./models/siglip2/vision_model.onnx
      preset: siglip
      size: 224
      outputs:
        - name: embedding
          tensor: pooler_output
```

Absent `image.onnx`, image sessions load the top-level `onnx` graph as before
(only a graph that implements the image branch from the image input alone can
serve `EMB.IMG` this way). With `image.onnx`, preprocessing metadata
(`preprocessor_config.json`, model `config.json`) is resolved beside the image
graph first, then from the top-level `onnx` graph's directory; the dual-encoder
dimension check, cache keys, and output handling stay unchanged. A missing or
unreadable `image.onnx` fails model load naming the model and path. Check
pairing with `EMB <model> ...` and `EMB.IMG <model> ...` producing vectors of
the configured `dim`. A full walkthrough is in
[Image models](image-models.md#split-siglip2-exports).

### Script entries

A `scripts` entry is either a path or a mapping:

| Field | Description |
|---|---|
| `path` | Lua source file (required) |
| `config` | Table exposed to the script as `emb.script.config` |
| `warm` | Load-time calls: `{args: [...], texts: [...]}` |
| `args` | Arguments passed to each load-time call (inside `warm`) |
| `texts` | Texts passed to each load-time call (inside `warm`) |

### Quantized weights

`quantize` decides whether a pre-quantized sibling wins over the file `onnx` names. A
checkpoint that publishes only an int8 file is mounted by naming that file; the graph's
inputs and outputs are read from the file itself, so a reduced export (one that omits
`last_hidden_state`) mounts the same way.

```yaml
models:
  laya:
    onnx: ./models/laya-typed/model.onnx       # or ./models/laya-typed/model_int8.onnx
    tokenizer: ./models/laya-typed/tokenizer.json
    quantize: auto                              # loads model_int8.onnx when it is beside it
```

With `auto`, drop `model_int8.onnx` beside the fp32 file and the next boot loads it and
says which file it resolved. Prefer an explicit path when a directory holds several
checkpoints.

### Weight memory on the CPU execution provider

Resident memory is set by what the execution provider materializes, not by the file size,
and it grows on the first inference rather than at load. Measured with the decision
checkpoint (ModernBERT-large) on this machine, one worker, one request:

| weights on disk | RSS after load | RSS after the first call |
|---|---|---|
| 807 MiB (fp16 export) | 2725 MB | 4897 MB |
| 483 MiB (int8 export) | 1235 MB | 2280 MB |

`intra_op_threads` 1 and 4 land within 40 MB of each other, so this is not arena
spawning: the provider expands the weights to fp32 to compute with them (and the int8
path keeps fp32 copies of what it dequantizes). Size a host from the *resident* figure —
roughly 3-6x the weight file — and prefer an int8 export where memory binds rather than
throughput: the table above is the same model answering the same request.

A scripted model's `dim` and `output_tensor` are auto-detected from its graph and then
unused — the preset names its own inputs and outputs. A reduced export with no rank-3 output
therefore reports `dim: -1` and may pick either of its rank-2 outputs (`logits` /
`act_logits`), which does not change an `EMB.EVAL`/`EMB.EVSHA` answer.

### Split exports (graph + external weights)

Most exports keep their weights inside the graph file. Some publish a small graph and put
the weights beside it, as `onnx-community` exports do:

```
onnx/model.onnx        4.4 MB    the graph
onnx/model.onnx_data  1685 MB    the weights ONNX Runtime reads beside it
```

The downloader fetches both and writes them into the model directory under the same base
names, so the graph finds its weights where it expects them; a repository whose graph holds
its weights inline gains no extra transfer. A sidecar that exists but fails to transfer
fails the download and removes the just-downloaded graph, so no half-published export sits
in the cache — a cache left by an earlier version can be repaired by deleting the graph
(the load error names the missing `_data` file), and the next boot re-fetches the pair.

When a cached graph exists, startup checks its configured tokenizer and every
external-data file recorded in the graph. Missing files are downloaded
individually through atomic temporary files; transfer or non-absence filesystem
errors fail model loading without replacing the cached graph. Image-only models
with no tokenizer configured remain valid, and complete caches make no network
requests.

## Thread budget

`cpu_budget` is process-local and defaults to `auto`. The server keeps the
fractional cgroup quota separate from integer capacity and Go scheduler
parallelism. Automatic capacity floors the detected quota (minimum one), then
reserves two CPUs at 8+, one at 4–7, and none below four. On an 8-CPU task the
initial inference budget is six. `cpu_reserve` overrides that reserve when the
budget is `auto`; it must be smaller than detected capacity. A numeric
`cpu_budget` is an explicit final budget and cannot be combined with
`cpu_reserve`. A budget above detected capacity starts with a warning.

With the default `auto` plan the server can lend **one** reserved CPU token
to queued inference. It samples once per second. A waiter or 10 ms of
accumulated gate wait in a second triggers a loan when process CPU usage is
below 90% of capacity. Two windows without pressure or use of the extra token
return it. CPU saturation, missing process CPU accounting or at least 100 ms
of measured cgroup throttling per second withdraw it and require two clear
windows before retrying. Running calls finish normally. Model layouts, the
queue bound and the CPU shares chosen at startup never change.

To keep the initial budget fixed, specify `cpu_reserve` (even the tier
default), set a numeric `cpu_budget`, or disable calibration. On four CPUs,
the default can move between three and four; `cpu_reserve: 1` holds three.

Models split the initial budget deterministically by `weight` (default 1). When
the configured weights and the one-unit-per-model floor would allocate more than
the budget (more models than the budget has units), the excess is reclaimed from
the smallest shares and smallest weights, so the shares always sum to the budget;
a reclaimed model keeps no reservation, runs at width one, and lives on capacity
its peers leave idle. The boot log names the reclaimed models and `EMB.INFO`
reports `cpu_share_reclaimed` per model.
One FIFO admission gate covers embedding, image, and script
ONNX runs; explicit over-budget runs execute alone. Automatic embedding and
image sessions disable ORT spinning (`allow_spinning: true` still overrides that
for a single caller that wants it). Set `cpu_budget: off` to restore legacy
session sizing and spinning behavior; this does not roll back the binary.

A run whose width does not fit waits for capacity, and a narrower run is
admitted into idle capacity past a wider one that is still blocked, so one slow
run does not park every later one behind it. The queue is bounded at twice the
initial budget in waiters: past that the server answers `ERR busy: admission queue full`
instead of queueing without limit. `admission_timeout` additionally bounds how
long a command may wait for admission (`10s` by default, an explicit `0` waits
without a deadline); an expired wait answers `ERR busy: admission timed out`.
Both the wait and the refusal are counted (see
[Operations](operations.md#reading-the-process-cpu-plan)). A deadline does not
interrupt a run that has already been admitted: work in flight completes, and
only the waiter stops. `EMB.MULTI` bounds the whole command with one deadline and
fails only the affected pair: a pair that cannot be admitted in time leaves its
MGET-style null slot rather than holding the command, where a plain `EMB`
answers the busy error.

### Startup calibration

`calibrate` defaults to `true` and applies only with `cpu_budget: auto`.
Defaults require no model-specific tuning. Precedence, highest first:

1. an explicit `workers` / `intra_op_threads` fixes that dimension and is never
   replaced by calibration (the other dimension is still calibrated);
2. an explicit numeric `cpu_budget` sets both the admission budget and the
   candidate ceiling;
3. `cpu_budget: auto` derives capacity and reserve;
4. `calibrate: false` skips the trials and keeps policy sizing — one session
   when batching, two workers at half the share (minimum one thread each)
   otherwise — while admission stays on;
5. `cpu_budget: off` restores legacy sizing, spinning, and shared scripted
   sessions, and bypasses calibration and admission entirely.

After the batch-determinism probe, each embedding model builds representative
short, typical, and long inputs from its own tokenizer (never user text),
runs one warmup pass, then measures deduplicated width × session candidates
that fit both the process CPU share and the model-size memory estimate. A
batching model's trial serves tiled multi-row runs (a representative batch, not
a single row), because width that barely helps one row is worth several threads
for a coalesced batch; the batch shrinks with the fixture's length so one long
run cannot spend the whole deadline. Each candidate is measured twice and keeps
its best score. Candidates whose output differs from the baseline, that report
no CPU accounting, or whose p95 exceeds twice the baseline p95 are rejected;
the highest measured rows per wall-clock second wins, and inside a 5%
run-to-run noise band the **wider** layout wins when the model batches (the
trial understates wide threads) and the lower-resource layout wins otherwise.
An explicit dimension, or a budget with only one candidate, skips the trials.

**Startup cost.** Calibration considers at most 12 candidates with a four-second
deadline per model. It checks the deadline between runs and estimates the next
trial's cost from the previous one. An in-flight native call can run past the
deadline; incomplete trials are never scored.

**Where calibration runs.** Off the request path, always. `preload: true`
decides the layout during boot (readiness waits for it); a model left lazy
starts its layout in the background when its first request arrives
(single-flight, so concurrent refusals start no second load), and requests that
arrive while its layout is undecided are answered `ERR not ready: model "x" is
initializing` rather than waiting for calibration. `EMB.MODELS` reports each
model's state (`ready`, `loading`, `uninitialized`, or `failed`; a failure's
reason stays in the server log), so a lazy path is observable instead of just
slow. For a model on a serving path, set
`preload: true`: readiness then waits for the layout at boot instead of the
first requests after a cold start being refused.

**Fallback and unresolved outcomes.** Invalid fixtures, an unusable tokenizer, or
an explicit width wider than the model's share keep the policy-derived layout and
report a **fallback** with its reason (`invalid_limits`, `invalid_fixture: …`,
`over_budget`). A search that ran but produced no calibrated choice — a failed
baseline, unavailable CPU accounting, a rejected tail, or an expired deadline —
is recorded as **unresolved** with its reason (`baseline_failed`,
`cpu_accounting_unavailable`, `p95_regression`, `deadline`, `no_valid_candidate`)
and keeps the policy layout. There is one exception for unbatched models:
if completed trials showed that more workers at the same thread width beat
the measured policy layout by over 5%, the server keeps that winning pool
even if it runs out of time. This is reported as `unresolved` with reason
`deadline_measured`, not as a completed calibration. The CPU and memory
limits still apply. Automatically sized, unbatched CPU workers using one
intra-op thread and sequential execution share the loaded graph. Each has
private tensor buffers and a separate admission charge. `workers` and
`embed_sessions_total` count execution slots, not copies of the weights.
Explicit worker counts retain independent sessions.

With two preloaded CPU embedding models and automatic settings, the server
loads the smaller share first. On four CPUs, if the one-token model falls
back to unbatched execution (`over_budget`), it can use a third shared
worker. If the batched companion then runs out of calibration time, it
uses one thread so both pools can run together when the reserve is lent.
A completed calibration still wins. This can reduce dispatch wait on paired
searches at the cost of slower individual batches. Check `EMB.INFO` for
the actual worker counts and widths.

The pair policy requires the automatic reserve, default weights, automatic
workers and widths, sequential execution and no configured script sessions.
Lazy models and explicit capacity profiles keep independent sizing.
`capacity: throughput` still opts an individual unbatched model into the
extra worker on a one-token `over_budget` fallback. In both cases the CPU
and memory caps apply, and every worker must acquire admission; the extra
worker does not reserve another CPU.

The boot log and `EMB.INFO` (`calibration_source`,
`calibration_reason`) make all of this distinguishable from a calibrated choice.
A batch-determinism probe failure turns batching off *before* calibration, so a
degraded model is calibrated for single-row inference and cannot keep
batch-sized worker defaults.

**What it cannot guarantee.** Calibration is a measured startup choice for this
process on this host. It does not change a running layout (restart to re-tune),
does not create CPU isolation, does not benchmark multiple models jointly, and does
not account for inter-op threads, tokenization, Go code, or sidecars. The
admission budget bounds admitted intra-op work, not physical CPU use. A busy or
noisy host can select a suboptimal layout; `calibrate: false` or explicit
values are the deterministic escape hatch.

The budget bounds admitted intra-op work, not all process CPU use or physical
cores. Tokenization, inter-op work, Go code, and sidecars remain outside that
bound. A reserve is headroom, not CPU isolation. Session layouts are selected
at startup; changing limits requires a restart.

Legacy layout measurements on the reference host (10 cores, GLiNER2 int8,
36-text corpus, no reply cache) at concurrency 8, before the process budget:

| workers × threads | serial p50 | c=4 p50 | req/s | p99 |
|---|---|---|---|---|
| 8 × 1 | 38 ms | 39 ms | 184 | 72 ms |
| 4 × 2 | 23.6 ms | 26.7 ms | 143 | 103 ms |
| 2 × 4 | 16 ms | 38 ms | 98 | 154 ms |
| 1 × 8 | 13–17 ms | 58 ms | 63 | 268 ms |
| 4 × default (8) | 29 ms | – | 24 | 865 ms |

`8×1` gives the best tail and throughput; `4×2` trades some of that for a
better serial latency. Pick from the production `dispatch_wait_us` and `run_us`
counters (see [operations](./operations.md)), not from the laptop numbers
above.

## Shared scripted sessions and spinning

With `cpu_budget: off`, each scripted session is shared by `script_callers_per_session`
(4) evaluations, and spinning is off while a session is shared. A lone scripted
model therefore does not serialize behind one session: measured on the
reference host, one session × 8 threads with 4 callers and spinning off gives
146 req/s where the old `cores−2`-per-session default gave 24. Set
`allow_spinning: true` or `script_callers_per_session: 1` to get ORT's spinning
back (about 1 ms better serial latency for a single caller).

The legacy recommended layout for `script_workers: 2` on
10 cores, is **2 sessions × 4 threads, 4 callers, spinning off**. Measured on
the same host (10 cores, GLiNER2 int8, 36 texts) with 8 intra-op threads total:

| layout | c=1 p50 | c=4 p50 | req/s | sessions |
|---|---|---|---|---|
| 4×2 (default before this change) | 23.0 ms | 29.2 ms | 133 | 4 |
| 4×2, spinning off | 24.4 ms | 27.9 ms | 145 | 4 |
| **2×4, 4 callers, spinning off** | 19.4 ms | 26.7 ms | 164 | 2 |
| 1×8, 4 callers, spinning off | 18.7 ms | 29.5 ms | 146 | 1 |
| 2×4, 4 callers, spinning on | 15.8 ms | 30.0 ms | 118 | 2 |

`script_callers_per_session` does **not** add sessions — the thread budget above
counts distinct sessions, so sharing sessions is the memory-for-parallelism
saving, not a way to exceed the core budget.

### Runtime autotuning

With `capacity: auto` (the default) the server classifies each scripted model's
traffic every second as `idle`, `latency`, `throughput`, or `saturated` from the
dispatch-wait/run-time ratio, in-flight count, and process CPU, and adapts the
per-session concurrency allowance within `script_callers_per_session`:

- `throughput` expands the allowance straight to the cap after one window, so
  a burst never queues behind a low allowance.
- `latency` halves it after ten consecutive windows (~10 s), so a short serial
  lull does not starve the next burst.
- `idle` holds the current allowance (no traffic is not evidence of a
  latency-sensitive workload).
- `saturated` never grows; it logs a recommendation to raise `script_workers`
  or `intra_op_threads` instead, because more concurrency cannot create CPU.

The controller never changes the session count or per-session thread count at
runtime. `capacity: latency` or `throughput` pins the creation-time layout
without runtime adaptation; `autotune: off` keeps concurrency fixed. See
[operations](./operations.md#autotune-state) for the observable state.

## Image models and preprocessing parity

A model accepts `EMB.IMG` only when it declares an `image:` block. The block
declares the image input, the square `size`, an optional `preset`, and an
ordered `outputs` list — the complete set of products the branch serves, each
its own reply name. There is no default output: a bare `EMB.IMG` returns every
one of them.

Each output is `{name, tensor, select, start, grid}`: `name` is the reply key,
`tensor` the graph output it reads, and `select` (`none` | `cls` | `mean` |
`tokens`) how its rows are reduced — unset uses the model's `pooling`, else the
tensor's rank. `tokens` emits every row from `start`, L2-normalized per row, and
requires a `grid` (the patch edge): unset, it comes from the model's
`config.json` as `size / patch_size`, and `start` from `1 + num_register_tokens`.

Preprocessing fields (`crop`, `resample`, `rescale`, `mean`, `std`) are all
optional and resolved per field in a fixed order: explicit key →
`preprocessor_config.json` → the named `preset` → the ONNX graph (a rank-4 image
input's name and static spatial dimensions) → documented defaults. An
undeterminable `size` is a load error naming the field. `crop: center` resizes
the shortest edge then center-crops (CLIP); `crop: none` resizes directly to
`size×size` (SigLIP, DINOv3).

| Field | Default | Description |
|-------|---------|-------------|
| `onnx` | the model's top-level `onnx` | Image branch graph path; set for split text/vision exports (e.g. SigLIP2 `text_model.onnx` + `vision_model.onnx`) |
| `input` | auto-detected | ONNX input tensor that receives the pixel tensor |
| `size` | auto-detected | Target square edge length; an undeterminable value fails the load |
| `preset` | unset | Family profile (`clip`, `siglip`, `imagenet`, `dinov3`) filling unspecified preprocessing fields |
| `crop` | `none` | `none` resizes directly to `size×size`; `center` resizes the shortest edge then center-crops |
| `resample` | `bicubic` | Resize kernel: `nearest`, `bilinear`, `bicubic`, or `lanczos` |
| `rescale` | auto-detected (1/255) | Multiplier applied to each pixel in [0, 255] after resize |
| `mean` | auto-detected | Per-channel RGB normalization mean |
| `std` | auto-detected | Per-channel RGB normalization standard deviation |
| `outputs` | — (no default output) | Ordered list of the named products the branch serves; a bare request serves all of them |
| `name` | required per output | Reply key the product is served under |
| `tensor` | auto-detected per output | Graph output tensor the product is read from |
| `select` | the model's `pooling`, else the tensor's rank | Row reduction: `none`, `cls`, `mean`, `tokens`, or `map` |
| `start` | `0` (or the model's register-token layout) | First token row of a `tokens` output |
| `grid` | the preset's, else `config.json`'s `size/patch_size` | Patch edge of a `tokens` output |

| preset | mean / std | rescale | resample | crop | layout |
|---|---|---|---|---|---|
| `clip` | `0.48145466, 0.4578275, 0.40821073` / `0.26862954, 0.26130258, 0.27577711` | 1/255 | bicubic | center | — |
| `siglip` | 0.5 / 0.5 | 1/255 | bicubic | none | — |
| `imagenet` | `0.485, 0.456, 0.406` / `0.229, 0.224, 0.225` | 1/255 | bicubic | none | — |
| `dinov3` | `0.485, 0.456, 0.406` / `0.229, 0.224, 0.225` | 1/255 | bilinear | none | `grid = size/patch_size`, `start = 1 + registers` |

The boot log prints the resolved plan with each field's source, so a wrong
family default is visible rather than silent. `workers` bounds the image session
pool exactly as it bounds the embedding pool (unset auto-tunes by RAM, or
defaults to one session on CUDA).

**Tokenizers.** A model that declares an `image:` block loads without
`tokenizer.json` (a DINOv3 export ships none). A text command on such a model
fails with an error naming the model and the missing tokenizer; a text-only
model without one still fails at load.

How to add a family, the DINOv3 catalog and both published export dialects:
[docs/image-models.md](image-models.md).

**Dual-encoder pairing.** When one model serves both `EMB` (text) and `EMB.IMG`
(image), the two branches must land in the same embedding space. The server
fails model loading when `dim` and any image output's dimension disagree naming
that output, so a text-to-image search can never silently degrade to
incomparable vectors.
Use the paired split export with `image.onnx` set to the matching vision graph
(`text_model.onnx` + `vision_model.onnx`). `EMB.IMG` supplies only the image
tensor, so a fused graph that also requires `input_ids` fails with a missing
input; point `image.onnx` at the vision-only graph. Do not mix an unrelated
vision checkpoint with a text model.

**Preprocessing parity caveat.** The Go preprocessing pipeline is within a
documented tolerance of the Python/Pillow reference, not bit-identical (their
resize kernels differ). Embeddings computed by `emb` are therefore not expected
to match a Python pipeline element-for-element. **Do not mix pipelines for one
index:** if documents were indexed with Python preprocessing, do not query with
`emb` (or vice versa) — pick one and use it for both sides. Clients that need
exact reference parity should preprocess with their own pipeline and send the
tensor through `EMB.EVAL` + `emb.run`.

## Preloading scripts

Scripts normally enter the cache via `EMB.SCRIPT LOAD`, which costs a client
round-trip and a server-side compile on first use. For deployments with known
scripts, declare them in model config and the server reads, validates, and
precompiles them at boot so `EMB.EVSHA` works immediately:

```yaml
models:
  minilm:
    model_repo: Xenova/all-MiniLM-L6-v2
    scripts:
      - scripts/classify.lua      # relative → config file's directory
      - /etc/emb/normalize.lua    # absolute, used as-is
```

A bad script (missing file, invalid Lua, oversized) is **fatal at boot** — the
server refuses to start half-configured, matching existing model validation
semantics. Preloaded scripts are indistinguishable from dynamically loaded
ones: `EMB.SCRIPT EXISTS` reports `1`, `EMB.EVSHA` replies immediately, and
`EMB.SCRIPT FLUSH` drops them like any other cache entry.

## Batching

Batching is **on by default** for every model, so no config is needed for the
performance path: a window coalesces concurrent requests (including `EMB.MULTI`
pairs) into shared ONNX runs, a token budget bounds each run, and dedicated
tokenizer workers hide tokenization behind inference. `timeout: 0` opts out.
A dispatch starts the window: requests that arrive while a run is in flight,
and for the remainder of the window after it, share the next batch. When the
run loop has been idle longer than the window, the first request is served
immediately rather than waiting it out.
| Field | Default | Description |
|-------|---------|-------------|
| `timeout` | `1` (ms) | Batching window; `0` disables batching and uses the worker pool |
| `max_batch` | `32` | Requests per window |
| `max_batch_tokens` | `16384` | Real tokens per window; `0` counts requests only |
| `tokenize_workers` | `min(4, cores)` with batching on | Tokenizer goroutines |

`max_batch_tokens` is a hard bound for combined requests: if adding the next
whole request would cross the limit, the current window closes first. A
single request larger than the limit gets its own window. `0` keeps the
count-only policy, without padding-aware dispatch.

On CPU with a positive budget, the batcher also closes a window if joining would
add at least 32 padded token slots **and** more than 25% of the separate
cost. For example, 16 and 128 tokens run separately (144 slots instead of
256); two 128-token rows can still share one run.

To avoid changing the CPU softmax reduction order, the batcher keeps rows
with a partial four-token group after a full group from crossing the next
multiple of four. A 13-token row can share width 15 but not 16. A multi-text
`EMB` still counts as one request, but incompatible rows may run separately
inside its window.

For a single CPU command within the token budget that needs no such
separation, the batcher can group rows up to half the longest length
in a separate run. It does so only when this saves at least 64 slots and
at least 25% of the padded work. For example, lengths 12, 44 and 128 use
216 slots (two rows at 44 and one at 128) instead of 384. When several
multi-text commands share a window with no single-text requests, the batcher
can group similar lengths across commands: two such commands can use three
two-row runs. Neither policy extends the collection window.

On CUDA, extra launches can cost more than the padding they save. Length
differences do not close a window early. Single-text windows run together.
For multi-text work with a positive token budget, CUDA uses at most two runs,
and only splits when doing so saves at least 512 padded slots and at least
25% of the unsplit work. The configured token and request limits still apply.

The server returns one ordered reply per command. `EMB.STATS` counts the
actual inference runs and successful token slots, not one run per reply.

`EMB.MULTI` processes pairs with bounded concurrency (≤ the machine's `GOMAXPROCS`),
so request storms can't spawn unbounded goroutines that starve inference.

## Batch determinism (automatic, no config)

Embeddings served by a batched model are guaranteed to be a deterministic
function of the input text: the same text returns identical output regardless of
which other texts share its inference batch. On the CPU execution provider the
returned bytes are **byte-identical** across batch compositions. On a non-CPU
provider (including CUDA), every element may differ by at most the model's
effective `batch_determinism_tolerance` (default `1e-4`; set `0` to restore
byte-exact comparison). Most graphs satisfy this out of the box — fp32 exports,
and int8 exports with static (baked) activation scales (QDQ).
Dynamic-quantized int8 exports do **not**: they derive activation scales from
the whole batch tensor's min/max (`DynamicQuantizeLinear`), so each text's
vector shifts slightly depending on batch composition.

Whenever a model loads with a batching window enabled, emb compares two
fixed texts embedded alone and together. CUDA also checks every row of
eight-text batches with similar and mixed lengths against solo inference.
The verdict is cached for the model's lifetime. The probe guards against
dynamic-scale and reduction-order drift but cannot prove correctness for
every batch shape. Use `batch_determinism_tolerance` to bound CUDA elementwise drift,
and `0` only when byte-exactness is required (as on CPU):

- **Probe passes** (fp32 / static-QDQ graphs): batching stays enabled.
- **Probe fails** (batch-dependent or numerically drifting graphs): the model automatically
  degrades to the unbatched worker pool (single-row inference — deterministic),
  with a logged warning; `batching.timeout: 0` is *not* required and provides
  no additional determinism.

There is no flag to re-enable batching on a failing graph. Operators who must
keep batching *and* determinism should serve a deterministic export (see
below), and can gate deployments on the boot-log degradation line:

```
batch_determinism=failed reason=dql_batch_dependence
```

The verdict is observable per model: `EMB.INFO <model>` reports
`batch_determinism` (`passed` | `failed` | `untested`),
`batch_determinism_reason`, the effective `batching_timeout_ms` (0 when a model
degraded or was configured unbatched), and `batch_determinism_tolerance`
(`0` on CPU or when byte-exact is configured). `EMB.STATS` reports the verdict,
effective tolerance, and resolved provider per loaded model. `untested` means
batching is off by config (`timeout: 0`), so nothing needed gating.

### Keeping int8 size *and* batching (deployment guidance)

If the int8 dynamic-quantized export fails the probe, the documented path to
regain batching without quadrupling memory is a **static-quantized (QDQ)**
export: activation scales baked as constants from a calibration pass (optimum `ORTQuantizer.fit` with an `is_static=True` quantization config over a representative corpus, then `ORTQuantizer.quantize`), which
contains no batch-sensitive op and passes the probe. fp32 exports are the
zero-effort alternative (larger, slower, but batch-invariant and
byte-deterministic).

## Caching

Embeddings are cached by `model:text` key in an in-process LRU, so repeated
texts skip ONNX inference entirely. Configure via the `cache:` YAML key or the
`-cache` CLI flag:

| Value | Behavior |
|-------|----------|
| *(empty)* | Cache disabled (default) |
| `auto` | ~13% of total RAM: 20% of memory left after a 10% safety margin and a 25% model reserve, floored at 64MB. No fixed byte cap — scales with the machine |
| `1GB`, `256MB`, … | Explicit byte budget (`docker/go-units` sizes) |
| `25%` | Percentage of total system RAM (explicit operator choice — no safety margins applied) |

```bash
./bin/emb -config config.yaml -cache auto   # ~13% of RAM on this machine
./bin/emb -config config.yaml -cache 25%    # a quarter of RAM
./bin/emb -config config.yaml -cache 2GB    # fixed budget
```

Invalid sizes or percentages (e.g. `150%`, `abc`) fail startup with a clear
error. Live cache stats — hits, misses, hit rate, evictions, entries, and byte
usage — are visible per model via `EMB.INFO <model>` and globally via `INFO` and
`EMB.STATS`. See [BENCHMARK.md](../BENCHMARK.md) → *Cache* for hit-rate
measurements.

Entries include key, value, and per-entry overhead in the byte budget. A write
that cannot fit by itself is skipped without evicting entries or replacing an
existing value; inference still returns its computed result. Admissible growing
replacements evict least-recently-used entries as needed. This bounds accounted
live cache storage, not process RSS or values retained by in-progress snapshots.

## Persistent cache snapshots

Snapshots optionally preserve the in-process LRU across restarts. They are
inspired by Redis RDB operationally, but are a small emb-specific streaming
format and are **not RDB-compatible**. Persistence is completely dormant when
`cache_file` is empty: no coordinator, timer, fingerprinting, serialization,
filesystem work, or cache hot-path checks are created.

| Setting / CLI flag | Default | Live update | Meaning |
|---|---:|---:|---|
| `cache_file` / `-cache-file` | empty | yes | Snapshot path; empty disables persistence |
| `cache_load` / `-cache-load` | `true` | restart | Restore at startup when the file exists |
| `cache_save` / `-cache-save` | empty | yes | Positive automatic-save interval; empty disables periodic saves |
| `cache_save_on_shutdown` / `-cache-save-on-shutdown` | `true` | yes | Save a dirty cache after inference drains and before model close |
| `cache_restore_limit` / `-cache-restore-limit` | `auto` | restart | Maximum restore memory as `auto`, bytes, or percentage of host RAM |
| `cache_restore_reserve` / `-cache-restore-reserve` | `10%` | restart | Host memory kept free during restore |
| `cache_save_rate_limit` / `-cache-save-rate-limit` | `0` | yes | Output rate such as `100MB/s`; `0` is unlimited |

Startup restore streams into an unpublished staging cache. Its effective
ceiling is the smallest of the configured cache budget, `cache_restore_limit`,
and sampled host headroom (`total RAM - current RSS - reserve`). Compatible
entries are admitted MRU-first; checksum failure leaves the live cache empty.
Model/tokenizer fingerprints are streamed once and cached, so periodic saves
do not repeatedly read model artifacts.

The script reply-key identity upgrade intentionally makes legacy script replies
cold: requests recompute them, while compatible text/image entries still hit.
The snapshot format is unchanged; restored legacy script entries remain bounded
and leave through normal eviction. Current script replies survive save/restore.
No legacy-key fallback is used, and rolling back restores the old cache bugs.

Automatic and manual saves briefly capture immutable entry descriptors under
the cache mutex, then encode, checksum, throttle, sync, and rename in a
background goroutine. Inference and all database commands continue during
that work. Only one save runs at a time; clean timer ticks are coalesced and
`EMB.SAVE` reports an overlap error. Files are written through an owner-only
`0600` temporary file and atomically renamed, preserving the prior snapshot
until the replacement is complete.

The generation is recorded before shard capture. A write racing after its shard
has been copied leaves the live cache dirty, so a later periodic or shutdown
save captures it; captures are not transactional across all shards. Shutdown
waits for an overlapping save, rechecks that generation, and writes a final
snapshot only when still dirty and time remains in the shutdown context.

Snapshot files contain original input text and embedding bytes. Protect or
encrypt their storage as the source data requires. They are a disposable
warm-start optimization, not a durable database or backup; deleting a bad or
incompatible file is always safe.

Live changes to `cache_file` and the `EMB.SAVE` command require either a
configured `password` or a loopback-only `listen` address. The default
listener (`:6379`) binds every interface, so with no `password` set the server
rejects those commands with an explicit error rather than letting an
unauthenticated client point snapshot writes at an arbitrary path. Bind
`localhost` for a password-free deployment, or set `password` (and `AUTH`)
when serving non-loopback clients.

The same gate covers `CONFIG SET` for the request caps
`max_command_bytes`, `max_image_pixels`, `max_images`, `max_texts`, and
`max_pairs`: an exposed, unauthenticated client cannot change or clear its own
guards, while a loopback or authenticated client can still set them, including
`0` for unlimited.

## Shutdown

SIGTERM, SIGINT, and the `SHUTDOWN` command run the same sequence. These
parameters shape it; see [Operations → Shutdown](operations.md#shutdown) for the
order and [SHUTDOWN](commands.md#shutdown) for the command.

| Setting / CLI flag | Default | Live update | Meaning |
|---|---:|---:|---|
| `shutdown_timeout` / `-shutdown-timeout` | `0` | yes | Grace period in **integer seconds**. While clients other than blocked `SHUTDOWN` callers are connected, the server keeps serving and accepting connections for up to this long (checked every 100ms). `0` stops clients immediately, like a standalone Redis |
| `shutdown_on_sigterm` / `-shutdown-on-sigterm` | `default` | yes | Flags SIGTERM runs the shutdown with: a space-separated combination of `default`, `save`, `nosave`, `now`, and `force` |
| `shutdown_on_sigint` / `-shutdown-on-sigint` | `default` | yes | Same for SIGINT (Ctrl+C) |

```yaml
shutdown_timeout: 15          # let a load balancer deregister this instance
shutdown_on_sigterm: nosave   # container stops never write the final snapshot
shutdown_on_sigint: default
```

```bash
./bin/emb -config config.yaml -shutdown-timeout 15
```

`SAVE` / `NOSAVE` override `cache_save_on_shutdown` for one shutdown;
`default` leaves that setting in charge. `shutdown_timeout` is rejected when it
is negative or fractional, and `save` with `nosave` is rejected in either signal
parameter.

`CONFIG GET` / `CONFIG SET` accept both spellings of every parameter: the
canonical underscore form (`shutdown_timeout`) and Redis's hyphenated form
(`shutdown-timeout`). Replies always name parameters with underscores. A change
applies to the next shutdown, never to a grace already running.

## Telemetry (OpenTelemetry)

`emb` can export its metrics as OpenTelemetry signals over OTLP/HTTP, so a
collector or a vendor backend (Datadog, for example) can pick them up without a
bespoke RESP poller. Export is **off** unless an endpoint is configured; with no
endpoint the server makes no outbound connection.

Exported counters and gauges come from the same aggregation that feeds `INFO`
and `EMB.STATS`, so they cannot drift from the commands. Counters are exported
with **delta** temporality (the increase since the previous export); gauges
report their current value. Process metrics use OpenTelemetry semantic-convention
names (`process.memory.usage`, `process.cpu.time`, `process.uptime`); server
metrics use an `emb.` prefix (`emb.requests`, `emb.tokens`, `emb.errors`,
`emb.active_requests`, `emb.connections`, `emb.cache.*`, `emb.models.loaded`,
`emb.truncated.*`, `emb.net.*`). Per-model series carry a `model` attribute.

Per-model inference timing is exported as cumulative sums, never pre-averaged:
`emb.dispatch.wait` and `emb.inference.duration` (seconds spent waiting for an
inference slot and doing inference work), `emb.inference.runs`, and the separate
scripted-evaluation series `emb.script.dispatch.wait`,
`emb.script.inference.duration` and `emb.script.inference.runs`. Consumers
derive mean queue and inference times by dividing those sums by
`emb.inference.runs` (or the matching `emb.script.inference.runs`).
`emb.sessions.busy` and `emb.sessions.total` report the model's current session
occupancy, and `emb.padding.efficiency` its embedding tokens consumed divided by
token slots processed. A model with no embedding pool exports none of the
embedding timing or session series.

`emb.request.duration` is an explicit-bucket **histogram** of completed-request
latency in seconds, carrying the `model` attribute and delta temporality: each
datapoint's count, sum and per-bucket counts describe one export interval alone,
and the first export after startup emits none. The boundaries step roughly
2-2.5x from 50µs to 10s and the final bucket is the `+Inf` overflow, so p50/p95/
p99 are available to any backend without reading the bounded `MONITOR` ring. It
is measured directly as each request completes, so its population spans every
inference command (`EMB`, `EMB.MULTI`, `EMB.IMG`, `EMB.IMGMULTI`, `EMB.EVAL`,
`EMB.EVSHA`) and includes failed requests. It therefore does not cover the same
population as `emb.requests`, which counts the text pool only — do not expect
the histogram's count to equal a model's `emb.requests` delta.

| Setting / CLI flag | Default | Live update | Meaning |
|---|---:|---:|---|
| `telemetry.endpoint` / `-otel-endpoint` | empty | restart | OTLP/HTTP endpoint; empty disables export |
| `enabled` | `true` when an endpoint is set | restart | Enable or disable export explicitly |
| `telemetry.interval` / `-otel-interval` | `30s` | restart | Export interval |
| `telemetry.headers` / `-otel-header` (repeatable) | none | restart | Extra request headers, `key=value` |
| `telemetry.service_name` / `-otel-service-name` | `emb` | restart | `service.name` resource attribute |
| `telemetry.host` / `-otel-host` | hostname | restart | `host.name` resource attribute |
| `telemetry.attributes` | none | restart | Extra resource attributes |
| `telemetry.enabled` / `-otel-disabled` | `true` | restart | Explicit on/off |

The standard OpenTelemetry environment variables are also honored:
`OTEL_EXPORTER_OTLP_ENDPOINT`, `OTEL_EXPORTER_OTLP_METRICS_ENDPOINT`,
`OTEL_SERVICE_NAME`, `OTEL_RESOURCE_ATTRIBUTES`, `OTEL_METRIC_EXPORT_INTERVAL`
(milliseconds), `OTEL_EXPORTER_OTLP_METRICS_HEADERS`, and `OTEL_SDK_DISABLED`.
When a setting comes from more than one source, a CLI flag wins over the YAML
`telemetry:` block, which wins over the environment. `OTEL_SDK_DISABLED=true`
disables export regardless of the other sources.

```bash
# OTLP/HTTP to a local OpenTelemetry Collector (or the Datadog Agent on :4318)
./bin/emb -config config.yaml -otel-endpoint http://localhost:4318

# same thing through the environment
OTEL_EXPORTER_OTLP_ENDPOINT=http://localhost:4318 ./bin/emb -config config.yaml
```

A bare endpoint gets the standard `/v1/metrics` path appended. An endpoint that
already carries a path (for example Datadog's direct intake) is used as-is.
`CONFIG GET otel*` reports the effective settings; they are read-only.
