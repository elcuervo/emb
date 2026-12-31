# Commands

Full reference for the `emb` command surface. See the
[README](../README.md) for install and quick start.

The machine-readable contract for this surface is [`commands.json`](../commands.json):
one entry per command with its grammar, accepted keywords, arity, flags, and — for
`EMB.IMG` and `EMB.IMGMULTI` — a JSON Schema for the reply. This table renders that
contract; `just commands-check` fails when the two drift, and clients validate their
builds against it (the Ruby gem does — see [Clients](clients.md#validating-a-client-build)).

| Command | Description |
|---------|-------------|
| `EMB <model> [BLOB\|VALUES] <text> [text...]` | Embed one or more texts. Default `BLOB`: single text → bulk string, multiple → array of bulk strings (float32 bytes). `VALUES`: `dtype`/`shape`/`values` envelope with decimal values |
| `EMB.MULTI [BLOB\|VALUES] <model> <text> [<model> <text>...]` | Embed texts across different models in one call; per-pair `VALUES` envelopes (with `model`) or null on failure |
| `EMB.IMG <model> [BLOB\|VALUES] [OUTPUTS <name>[,<name>...]] <bytes> [<bytes>...]` | Embed one or more images from raw JPEG/PNG/GIF/WebP bytes (each a binary-safe bulk). The reply is keyed by output name: one image → a map, several → an array of maps, null for failed/truncated slots. `OUTPUTS` narrows the projection (absent = every configured output). URLs are rejected |
| `EMB.IMGMULTI [BLOB\|VALUES] [OUTPUTS <name>[,<name>...]] <model> <bytes> [<model> <bytes>...]` | Embed images across different models in one call; one keyed map per pair, MGET-style per-pair nulls, and under `VALUES` each pair carries its `model` beside its outputs |
| `EMB.MODELS` | List loaded models with dimensions and status |
| `EMB.INFO <model>` | Model details: dim, workers, requests served, avg latency, batch determinism (`batch_determinism`, reason, effective timeout, and `batch_determinism_tolerance`), execution provider (`execution_provider`, `execution_provider_resolved` as `cpu`/`cuda`/`pending`, `execution_provider_reason`, `cuda_device_id`), CPU share/thread width/spinning, the embedding path's dispatch/admission/run timings and runs, the image path's preprocess/dispatch/admission/run timings, runs and session occupancy (`image_*`, separate from `embed_*` and `script_*`), `image_outputs` (each configured image product's tensor, selector, rows, dim and grid — read without running inference), and that model's own cache stats (hits, misses, rate, evictions, entries, bytes) |
| `EMB.STATS` | Server statistics: uptime, total requests, per-model breakdown, CPU allowance/budget/active peak, cache/connection limits, `per_model_images` (image phase totals plus busy/total sessions per model), mem (RSS MB), CPU user/sys usec, goroutines |
| `MONITOR [seq] [limit]` | Recent completed-request events from a bounded ring: `seq`, `at_us` (µs), `model`, `texts`, `latency_us`, `err`, then the request's own attribution — `cached_texts` (how many items the reply cache answered: texts, or for `EMB.IMG`/`EMB.IMGMULTI` the cache-served images, a fully cached image counting once), `attributed` (whether the server measured its phases), `dispatch_us`, `admit_us`, `run_us`, `preprocess_us` (image tensor preprocessing; text requests run none). Twelve fields in that closed order, a flat array under RESP2 and a map with the same names under RESP3; the six attribution fields are appended after `err`, so a client reading the original six positionally is unaffected. Incremental (`seq`) fetch; no text or image payloads |
| `EMB.READY` | Health check: `+OK` (ready), `-ERR <reason>` (loading, draining, no models) |
| `EMB.EVAL <model> <script> <numtexts> <text...> <arg...>` | Evaluate a Lua script once against a model (KEYS=texts, ARGV=args) |
| `EMB.EVSHA <model> <sha> <numtexts> <text...> <arg...>` | Evaluate a cached script by SHA (see `EMB.SCRIPT LOAD`) |
| `EMB.SCRIPT LOAD <model> <script>` | Compile, cache, and return the script's SHA1 |
| `EMB.SCRIPT EXISTS <model> <sha...>` | Which scripts are cached (1/0 per SHA) |
| `EMB.SCRIPT FLUSH [<model>]` | Clear cached scripts (all models when omitted) |
| `EMB.CACHE.FLUSH [model]` | Remove all cached embeddings, or only entries for one configured model; returns the removed count |
| `EMB.SAVE` | Accept an asynchronous cache snapshot; poll `EMB.STATS` or `INFO cache` for completion/failure |
| `EMB.HELP` | Command reference (includes the full script surface) |
| `INFO [section...]` | Redis-style INFO: `server`, `cache`, `keyspace`, `stats`, `memory`, `cpu`, `clients` |
| `CONFIG GET [glob]` / `CONFIG SET` | Read or live-tune runtime settings (see [Configuration](configuration.md)) |
| `SHUTDOWN [NOSAVE\|SAVE] [NOW] [FORCE] [ABORT]` | Stop the server with Redis's semantics (see [SHUTDOWN](#shutdown)) |
| `AUTH <password>` | Authenticate the connection (required if `password` is set) |
| `HELLO [2\|3]` | Negotiate the RESP protocol version for the connection (default 2); bare `HELLO` reports the current version |
| `PING` | PONG |

`EMB.INFO` and `EMB.STATS` report the current process CPU budget. With
automatic [reserve lending](configuration.md#thread-budget), `cpu_budget`
rises by one and `cpu_reserve` falls by one during a loan. `cpu_peak_tokens`
is a lifetime peak; even active tokens can exceed a newly reduced budget
while admitted work drains.
`EMB.STATS` carries `cpu_allowance`, `cpu_allowance_source`, `cpu_capacity`,
`cpu_reserve`, `cpu_budget`, `cpu_active_tokens`, `cpu_peak_tokens`, and the
admission pressure `cpu_admission_wait_us`, `cpu_admission_waiters`,
`cpu_admission_timeouts`, `admission_refusals` and `admission_timeout_ms`. It
also reports the kernel's CPU we could not use: `cpu_throttle_periods`,
`cpu_throttled_periods`, `cpu_throttle_usec` and `cpu_steal_usec`.
`EMB.INFO` carries each model's `workers`, `intra_op_threads`,
`cpu_thread_share`, `cpu_share_reclaimed`, `allow_spinning`, and the
`embed_dispatch_wait_us` /
`embed_admission_wait_us` / `embed_run_us` split of the embedding path — the
calibrated layout when calibration selected it. Those three timings — and the
`dispatch_us`, `admit_us`, `run_us` a `MONITOR` event carries — are attributed
per run: a request accounts for every run it made (one per text on the
worker-pool path, one per batch window on the batched path) rather than only the
last, and the wait a run paid at the gate is credited to that run instead of
being read from the session that served it, so one caller's wait is never
charged to another's run and the cumulative `embed_run_us` and
`embed_admission_wait_us` never decrease. `cpu_share_reclaimed` is 1 when
the configured weights over-allocated the process budget and this model gave up
its reservation (it then runs on capacity its peers leave idle). `calibration_source` reports how
the layout was chosen (`calibrated`, `unresolved`, `fallback`, `policy`,
`legacy`, or `none` before it is decided) and `calibration_reason` carries the
reason an unresolved or fallback layout was served. See
[Startup calibration](configuration.md#startup-calibration) for defaults,
precedence, and fallbacks, and
[Operations](operations.md#reading-the-process-cpu-plan) for what each timing
does and does not include.

The image path is attributed separately from `embed_*` and `script_*`:
`EMB.INFO` carries `image_preprocess_us`, `image_dispatch_wait_us`,
`image_admission_wait_us`, `image_run_us`, `image_runs` and
`image_sessions_busy`, the cumulative image phases plus the live busy gauge;
the opened session total is the existing `image_sessions` field. `EMB.STATS`
carries `per_model_images`,
a `" | "`-joined per-model string
`name: preprocess=<n>us dispatch=<n>us admit=<n>us run=<n>us runs=<n> busy=<busy>/<total>`,
present only for models with image traffic or an opened image pool. Reading either never opens an image
session, so an unloaded image path reports its unloaded state rather than
initializing the plan.

## SHUTDOWN

`SHUTDOWN [NOSAVE|SAVE] [NOW] [FORCE] [ABORT]` stops the server the way Redis
does. Flags are case-insensitive and may come in any order.

| Flag | Meaning |
|---|---|
| `SAVE` / `NOSAVE` | Write, or do not write, the final cache snapshot. They override `cache_save_on_shutdown`; `SAVE` with `NOSAVE` is a syntax error |
| `NOW` | Skip the grace period and stop clients immediately |
| `FORCE` | Accepted for Redis compatibility. emb's snapshot is a rebuildable cache, so a failed save never blocks exit and `FORCE` is always effectively set |
| `ABORT` | Cancel a pending shutdown; cannot be combined with any other flag |

Replies:

- `-ERR syntax error` for an unknown flag, `SAVE` with `NOSAVE`, or `ABORT`
  combined with any other flag. Nothing starts and the server keeps running.
- `+OK` to the aborting client when `SHUTDOWN ABORT` cancels a pending or
  running shutdown; `-ERR No shutdown in progress.` when there is nothing to
  abort.
- A shutdown caller receives **no reply**: it blocks (for the grace, then the
  drain) and its connection closes as the process exits, as with Redis. A
  second `SHUTDOWN` sent while one runs also blocks, and its flags are ignored.
- A blocked caller released by `ABORT` receives
  `-ERR Errors trying to SHUTDOWN. Check logs.`

The sequence is the same one SIGTERM and SIGINT run: the grace period
(`shutdown_timeout`, during which every command is still served and `EMB.READY`
replies `draining`), then the listening socket closes and clients stop —
idle connections close at once, a running command finishes and its connection
closes right after the reply, and commands not yet executing get no reply at all
(their connection closes, so clients see a connection error, never a RESP error).
Then in-flight inference drains, the final snapshot is attempted within the
drain budget, telemetry flushes, and ONNX Runtime resources are released.

Access control follows Redis protected mode: with a `password` configured,
`SHUTDOWN` requires authentication like any other command; without one, only
loopback clients may call it, and any other client gets
`-DENIED SHUTDOWN is only accepted from loopback clients when no password is
configured`.

## EMB.MULTI

`EMB.MULTI` embeds texts against different models in a single round trip and
answers with MGET-style partial failures: each reply is the vector for its
model, and a failed pair yields null in its slot without failing the rest.

```
redis-cli EMB.MULTI minilm "hello" siglip2 "a photo of a cat"
1) \x7c\x8e\x80\xbd...   (minilm, 384 floats)
2) \x4a\x9f\x31\xc2...   (siglip2, 768 floats)
```

## Image embeddings: EMB.IMG

`EMB.IMG` embeds images directly from their **encoded file bytes** — no base64,
no URL, no client-side preprocessing. RESP bulk strings are binary-safe, so a
client just sends the file:

```bash
# redis-cli -x reads the last argument from stdin:
cat cat.jpg | redis-cli -x EMB.IMG siglip2

# multiple images → one keyed map each (null on a failed/truncated slot):
redis-cli EMB.IMG siglip2 <cat.jpg bytes> <dog.png bytes>

# a model with two products: a pooled vector and a 14x14 patch grid
redis-cli EMB.IMG dinov3 <cat.jpg bytes>
redis-cli EMB.IMG dinov3 OUTPUTS patches <cat.jpg bytes>

# cross-model, MGET-style per-pair nulls:
redis-cli EMB.IMGMULTI clip <cat.jpg bytes> siglip2 <dog.png bytes>
```

The server decodes the image (PNG/JPEG/GIF/WebP), resizes/crops, rescales, and
normalizes it to the model's `pixel_values` tensor (`[1, 3, H, W]` float32 RGB),
then runs **one batched inference** for all images in the command, reading every
requested output from that same run. The chunk is bounded by the session batch
axis the graph declares, so a static batch-1 export (a kornia DINOv3 ONNX) runs
one image per session and still serves every slot.

### Grammar

`EMB.IMG <model> [BLOB|VALUES] [OUTPUTS <name>[,<name>...]] <bytes>...`

Both keywords sit in fixed positions: the reply format first, then `OUTPUTS`,
both before the first image argument. A keyword is only recognized when an image
argument follows it, so a trailing `VALUES` is an image, not a keyword.
`EMB.IMGMULTI` takes the same two keywords at position 1, before its first
model. Names are deduped and served in configured order; a name the model does
not configure fails the command (naming the configured outputs) before any image
is decoded. `EMB.IMGMULTI` narrows per pair, so a name one pair's model lacks
nulls only that pair.

`outputs` is a reserved model name, alongside `blob` and `values`.

### The reply is keyed by output name

```
one image       -> a map: {output_name: value, ...}
several images  -> an array of those maps, in request order, null per failed slot
value, BLOB     -> raw little-endian float32 bytes (rows * dim * 4)
value, VALUES   -> {dtype, shape, values [, grid]}
grid            -> [h, w] only on a token output
```

```text
# RESP2: one image, one output — a flat name/value array
EMB.IMG siglip2 <bytes>
*2
$9 embedding
$3072            # 768 float32 values
...

# RESP2: one image, two outputs — still one flat map
EMB.IMG dinov3 OUTPUTS embedding,patches <bytes>
*4
$9  embedding
$1536           # 384 floats
$7  patches
$677376         # 441 rows * 384 floats
...

# RESP2: two images — an array of two such maps
EMB.IMG dinov3 <a bytes> <b bytes>
*2
*4 ... (map a)
*4 ... (map b)

# RESP3 (HELLO 3): real maps, nested all the way
%1
$7 patches
...
```

A client therefore reads `reply["embedding"]` whether the model configures one
output or five; there is no positional form and no single-output compact form.
The same name/value shape is what `MONITOR` and `EMB.INFO` already return.

`VALUES` on a grid is large (~4.5× the `BLOB` equivalent, because decimal
floats): `BLOB` stays the documented default for token outputs. See
[docs/image-models.md](image-models.md#reply-sizes) for per-model sizes.

**Bytes only — the server never fetches URLs.** An `http(s):` or `data:` URI
argument is rejected with an error telling the client to fetch the image and
send its bytes. This keeps the request path network-free (no SSRF surface) and
makes image caching optimal: entries are keyed
`img:<model>:sha256(bytes):<output>`, so a changed image is always a different
key, each output is cached on its own, and a hit costs no decode or network.
Per-model stats and `EMB.CACHE.FLUSH <model>` cover every output of that model;
no image bytes are recorded in stats. A request whose outputs are all cached
reports its cache-served images in `MONITOR` with no measured phase work, while
a partial hit preprocesses and runs only the missing outputs, so its phases
cover the misses alone.

Image limits are configurable and enforced before decode/inference:
`max_images` (default 4096, `0` = unlimited), `max_image_bytes` (default 32 MiB),
`max_image_pixels` (default 33.5 MP, checked from the header), and the
command-wide `max_command_bytes` (default 64 MiB). A single bad or oversized
image fails only its own slot; overflow images past `max_images` are truncated
to null slots without being decoded. The command's one batched run must return
one slot per image; an output whose batch dimension disagrees is refused (the
server never pools or reads past the tensor) with
`image output "<name>" has batch dimension <received>, want <expected>`, and a
token output whose row count disagrees with `start`/`grid` is refused with both
counts named.
See [Configuration](configuration.md).

## Reply formats: BLOB and VALUES

`EMB` and `EMB.MULTI` accept an optional leading reply-format keyword,
mirroring RedisAI's `AI.TENSORGET <key> [META] [BLOB|VALUES]` (`EMB.IMG` takes it
at position 2, right after the model; `EMB.IMGMULTI` at position 1):

- **`BLOB`** (default) — the compact binary wire: raw little-endian float32
  bytes as bulk string(s). Fastest, and byte-identical to prior emb versions.
- **`VALUES`** — a self-describing envelope: `dtype` (`FLOAT`), `shape`
  `[m, dim]`, and a flat row-major `values` array of the embeddings as decimal
  floats. Handy for clients, tooling, and debugging that cannot decode raw
  float32 bytes.

```bash
redis-cli EMB minilm VALUES "hello world"
1) "dtype"
2) "FLOAT"
3) "shape"
4) 1) (integer) 1
   2) (integer) 384
5) "values"
6) 1) "-0.19744610786437988"
   2) "0.17766517400741577"
   ...
```

`EMB.MULTI ... VALUES` returns one envelope per pair (including a `model`
key, since per-pair dimensions differ across models), with nulls for failed
pairs. The keyword is detected only at its fixed position right after the
model name (or before the pairs) — it is never scanned from the text tail — so
trailing text that happens to read `BLOB` or `VALUES` embeds normally. The one
collision is a **first** text in a multi-text call: `EMB m VALUES hello`
treats `VALUES` as the keyword, so to embed the literal word first write it
twice — `EMB m VALUES VALUES hello` (or reorder the texts). As a safety
measure, `BLOB` and `VALUES` are reserved and cannot be used as model names.

## RESP3 and protocol negotiation

Connections speak RESP2 by default. A client can upgrade a connection to
RESP3 with `HELLO 3` (and back with `HELLO 2`); bare `HELLO` reports the
current version. Under RESP3:

- `EMB ... VALUES` values are typed RESP3 doubles (`,<decimal>`) instead of
  decimal bulk strings.
- `EMB.INFO`, `EMB.STATS`, `EMB.MODELS`, and `CONFIG GET` reply with maps
  instead of flat key/value arrays; nulls encode as `_` instead of `$-1`.
- `INFO` stays a bulk string in both protocols (as in real Redis), and errors
  stay simple errors.

The Ruby client ([`gems/emb`](../gems/emb/README.md)) keeps RESP2 and the binary
`BLOB` default; pass `format: :values` to opt into decimal replies. See
[Clients](clients.md).
