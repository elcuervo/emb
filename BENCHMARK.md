# Benchmarks

**emb**: RESP-compatible embedding server built on [tidwall/redcon](https://github.com/tidwall/redcon).

Benchmarks use the standard `redis-benchmark` tool which formats positional arguments as RESP commands via `redisFormatCommandArgv`. All results use `EMB minilm hello world` as the benchmark command with `Xenova/all-MiniLM-L6-v2` (dim=384) via ONNX Runtime.

**Hardware:** Apple M4, 24 GB RAM, macOS Sequoia 26.6.2 (10 CPUs = 4 performance + 6 efficiency). All tables were re-measured on this machine on 2026-10-12; the earlier M1 Pro / 32 GB numbers they replace are preserved in git history. The [CUDA GPU (Modal T4)](#cuda-gpu-modal-t4) section below is a separate shared-host first-look on a Tesla T4, not a continuation of these Apple M4 results.

**CPU partition:** every result set below is measured under a fixed partition of the
machine's CPUs. The **app partition** hosts the emb server (bounded by `GOMAXPROCS` +
`intra_op_threads`; hard-pinned with `taskset -c` on Linux), the **benchmark partition**
hosts the tooling (harness, parse-load generator, `redis-benchmark`). Default on the
reference machine: **6 app / 4 benchmark**. macOS has no affinity tooling, so there the
server is bounded by `GOMAXPROCS`/`intra_op_threads` only and the tooling runs free. The
partition is measurement methodology (a deployment-shaped CPU budget), not a throughput
knob.

**Comparability.** Absolute numbers are never comparable across hosts: the same binary
measures differently on a different CPU, kernel, cgroup quota, or neighbour load, so a
figure captured on one machine is not a gate on another. Performance gates therefore
compare a host with itself — a build against that host's own recorded baseline
(`bench/fargate`, refused across differing host fingerprints) or an adaptive arm against
a fixed-concurrency control arm measured in the same run (`just bench-smoke`). Which
hosts may produce evidence at all, and the ladder of hosts that qualify, is
[docs/performance-validation.md](docs/performance-validation.md).

**Methodology.** Every figure is the **median of repeated runs in one session**, with
the observed spread in parentheses. The server is warmed with a discarded
1,000-request run at the measured concurrency before each measurement: the first ONNX
inference otherwise dominates a short run's cumulative average (the same c=16 cell
measures 651 req/s cold and 2,069 req/s warm). Policy comparisons run their arms
alternately in a single session so host drift hits both equally. This host flips
between a fast (p50 7.6 ms) and a slow (p50 12.3 ms) regime, so absolute medians move
between sessions and only the interleaved ratios are stable — the spread is stated
rather than hidden.

## Prerequisites

```bash
nix develop                    # or: brew install redis && just build
```

## Single-threaded

One ONNX Runtime session, one intra-op thread, one Go scheduler thread — the layout
`cpu_budget: auto` selects under `GOMAXPROCS=1` (allowance 1, reserve 0, budget 1).

```
$ GOMAXPROCS=1 ./bin/emb -config config.yaml
```

| Clients | Pipeline | Requests | Req/s (median, min–max) | p50      |
|---------|----------|----------|-------------------------|----------|
| 1       | 1        | 500      | 618 (543–621)           | 1.607ms  |
| 8       | 1        | 2000     | 754 (576–756)           | 10.559ms |
| 16      | 1        | 2000     | 784 (735–785)           | 20.375ms |
| 1       | 8        | 2000     | 628 (591–629)           | 12.659ms |

```
$ redis-benchmark -p 6379 -q -c 1 -P 1 -n 1000 EMB minilm hello world > /dev/null  # warm
$ redis-benchmark -p 6379 -q -c 1 -P 1 -n 500 EMB minilm hello world
EMB minilm hello world: 618 requests per second, p50=1.607 msec
```

```
$ redis-benchmark -p 6379 -q -c 8 -P 1 -n 1000 EMB minilm hello world > /dev/null  # warm
$ redis-benchmark -p 6379 -q -c 8 -P 1 -n 2000 EMB minilm hello world
EMB minilm hello world: 754 requests per second, p50=10.559 msec
```

## Multi-threaded

One ONNX Runtime session at 8 intra-op threads — the layout `cpu_budget: auto`
selects on this 10-core machine (allowance 10, reserve 2, budget 8). This is the
default `config.yaml`, which carries no tuning keys; the automatic budget, not a
`workers` key, decides the width.

```
$ GOMAXPROCS=0 ./bin/emb -config config.yaml
```

| Clients | Pipeline | Requests | Req/s (median, min–max) | p50      |
|---------|----------|----------|-------------------------|----------|
| 1       | 1        | 500      | 730 (539–735)           | 1.363ms  |
| 8       | 1        | 2000     | 1,607 (1,600–1,619)     | 4.951ms  |
| 16      | 1        | 2000     | 1,915 (1,172–2,081)     | 7.747ms  |
| 64      | 1        | 2000     | 2,721 (1,955–2,729)     | 23.295ms |

```
$ redis-benchmark -p 6379 -q -c 16 -P 1 -n 1000 EMB minilm hello world > /dev/null  # warm
$ redis-benchmark -p 6379 -q -c 16 -P 1 -n 2000 EMB minilm hello world
EMB minilm hello world: 1,915 requests per second, p50=7.747 msec
```

A second 16-sample session measured the c=16 cell at 2,069 (1,423–2,116); the
1,172 minimum in the table above is a slow-regime sample, which is why the spread
is stated.

### Out of the box vs explicitly tuned (minilm)

`config.yaml` runs under `cpu_budget: auto` with calibration; the two other arms
are the kill switch and an explicit width. The arms are started, warmed and
measured alternately in one session (`just bench-ab`), so host drift hits both
equally. Cell: c=16, n=2000, `GOMAXPROCS=0`, `EMB minilm hello world`.

| arm | config | layout | median req/s | spread | ratio |
|-----|--------|--------|--------------|--------|-------|
| `cpu_budget: auto` (default) | `config.yaml` | 1 session × 8 threads | 1,288 | 1,280–2,049 | — |
| `cpu_budget: off` | `bench-cpu-budget-off.yaml` | legacy session sizing | 1,426 | 1,413–2,232 | **1.10× off/auto** (1.08–1.24) |
| explicit `intra_op_threads: 4` | `bench-cpu-budget-width4.yaml` | 1 session × 4 threads | 2,026 | 2,020–2,030 | 0.98× width4/auto |

```bash
$ just bench-ab config.yaml bench-cpu-budget-off.yaml 5 16 2000 6379 minilm "hello world" 0 1
$ just bench-ab config.yaml bench-cpu-budget-width4.yaml 5 16 2000 6379 minilm "hello world" 0 1
```

The absolute medians follow the host's regime (a separate 16-sample auto session
measured 2,069), so the interleaved ratio is the publishable figure: `cpu_budget:
off` is ~10% faster than the automatic budget at c=16, consistent with the
automatic policy disabling ONNX Runtime spinning when the key is unset. At c=64 the
ratio reverses (0.98×, auto ahead) and at c=1 the spread swamps the effect, so the
budget's cost is workload-shaped rather than a flat win.

## Cache

The LRU cache (`-cache` flag or `cache` config key) can optionally cache embeddings by `model:text` key. This avoids ONNX inference for repeated texts — a common pattern when the same queries arrive from multiple clients or across pipeline batches.

Enable with `-cache auto` (auto-tunes to ~13% of total RAM — 20% of memory after a 10% safety margin and a 25% model reserve, floored at 64MB — with no fixed byte cap), a human size (`-cache 1GB`), or a percentage of total RAM (`-cache 25%`):

```
$ ./bin/emb -config config.yaml -cache auto
```

### Cache hit (identical texts)

All requests send the same text. The first inference populates the cache; subsequent requests return instantly without ONNX. These are cache-hit figures, so the process CPU budget's layout does not apply — no inference runs.

| Clients | Pipeline | Requests | Req/s      | p50      |
|---------|----------|----------|------------|----------|
| 1       | 1        | 500      | 23,809.52  | 31µs     |
| 8       | 1        | 2000     | 133,333.34 | 63µs     |
| 16      | 1        | 2000     | 124,999.99 | 119µs    |
| 1       | 8        | 2000     | 400,000.00 | 23µs     |

```
$ redis-benchmark -p 6379 -q -c 1 -P 1 -n 500 EMB minilm "hello world"
EMB minilm hello world: 23809.52 requests per second, p50=0.031 msec
```

### Reply format cost: BLOB vs VALUES

`EMB` replies in two formats: `BLOB` (the default — raw float32 bytes, a
memcpy of the cached vector) and `VALUES` (a `dtype`/`shape`/`values` envelope
whose values are serialized as decimals, one `f32→f64→text` conversion per
dimension). Because the inference is cached, this comparison isolates the
**cache-hit reply-path cost** (server handling, reply encoding — decimal
conversion and wire size for `VALUES` vs a memcpy for `BLOB` — plus socket
I/O) — exactly why `BLOB` stays the default and `VALUES` is the opt-in path
for clients that cannot decode raw floats.

Measured on the same Apple M4 reference machine, `minilm` (dim 384), single
text `"hello"`, cache-hit (warmed), loopback, `-cache auto`, `redis-benchmark`,
2026-09-08 (RESP3 change):

| Clients | BLOB req/s | BLOB p50 | VALUES req/s | VALUES p50 | VALUES vs BLOB |
|---------|------------|----------|--------------|------------|----------------|
| 1       | 45,455     | 0.015 ms | 16,393       | 0.047 ms   | ~2.8× slower   |
| 16      | 125,000    | 0.119 ms | 33,333       | 0.367 ms   | ~3.8× slower   |

`BLOB` is the baseline — it carries **no penalty**; the reported slowdown is
entirely on the `VALUES` path. `VALUES` costs 3–4× the reply path on cache
hits: ~384 decimal conversions per query plus a reply roughly 3× the binary
size on the wire. Under `HELLO 3` the
`values` are typed RESP3 doubles of the same decimal text (the runs above do
not negotiate RESP3, so that encoding is not measured separately); `INFO`
stays a bulk string in both protocols. The binary `BLOB` path is byte-identical
to prior emb versions, so all uncached/cached throughput tables above are
unchanged by this feature.

### Cache miss (unique texts)

When every text is unique, the cache provides no benefit: throughput matches the
no-cache baseline (small lookup/insert overhead per request). Because
`redis-benchmark` sends the same command every time, simulate unique texts by
running without cache and treating the result as the miss baseline — see the
multi-threaded c1/c16 cells above (730 → c1, 1,915 → c16 req/s).

### Cache hit rate

`EMB.INFO <model>` exposes cache stats after running a mixed workload:

```
$ redis-cli EMB.INFO minilm
...
cache_hits: 45000
cache_misses: 5000
cache_hit_rate: 90.0%
cache_evictions: 0
cache_entries: 5000
cache_max_bytes: 107374182
cache_memory_bytes: 49200000
```

### Working-set retention: the 500MB cap vs `auto`

The old `auto` sizing capped the budget at 500MB, which evicts entries once the distinct-text working set exceeds ~310k entries (384-dim, ~1.6KB/entry). On a 24GB machine `-cache auto` now sizes to ~3.1GB (~13% of RAM): the same working set fits with zero evictions.

Experiment (macOS, 24GB RAM, minilm 384-dim): warm 400k distinct texts (~223s both runs), then replay the 10k *oldest* texts and read the replay-phase deltas from `EMB.INFO`:

| Cache | Warm | Replay (oldest 10k) | Replay hit rate | Evictions | Entries retained | Actual memory |
|-------|------|--------------------|-----------------|-----------|------------------|---------------|
| `500MB` (old cap) | 400k distinct | 10k | 0% | 98,085 | 311,915 | ~500MB (capped) |
| `auto` (3.1GB) | 400k distinct | 10k | 100% | 0 | 400,000 | ~640MB |

The 500MB run evicted the LRU tail (including all 10k replayed texts) before the replay; `auto` retained the entire working set. On larger instances the gap widens further since `auto` scales with RAM, and the retention ceiling is now ~half the machine, not 500MB.

### Visualize with xan

`xan` provides plot, spark, and hist commands for inline ASCII visualization. These work on any terminal and render directly in markdown.

#### Line plot: req/s vs clients

Compare how throughput scales with concurrency for cached vs uncached:

```bash
$ xan plot clients req_s -c config -L --cols 50 --rows 16 -G bench-compare.csv
```
```
400,000┼req_s    │    │     │    │    │┌───┼─────┐
       │    │    │    │     │  ⣀⣀⣀⣀⠤⠤⠤⠤│no-cache │
       │    │    │    │   ⢀⡠⠊⠉⠉  │    ││cache-hit│
       │    │    │    │ ⢀⠔⠁ │    │    │└───┼─────┘
       │    │    │    ⡠⠒⠁   │    │    │    │      
       │    │    │  ⡠⠊│     │    │    │    │      
200,000┼────┼────⢀⠔⠉──┼─────┼────┼────┼────┼──────
       │    │  ⡠⠔⠁    │     │    │    │    │      
       │    │⡠⠊  │    │     │    │    │    │      
       │  ⢀⠔⠉    │    │     │    │    │    │      
       │    │    │    │     │    │    │    │      
       │    │    │    │     │    │    │    │      
      0┼  ⠠⠤⠤⠤⠤⠤⠤⠤⠤⠤⠤⠤⠤⠤⠤⠤⠤⠤⠤⠤⠤⠤⠤⠤⠤⠤⠤⠤⠤⠤⠤⠤⠤clients
       └────┼────┼────┼─────┼────┼────┼────┼─────┼
      0     2    4    6     8   10   12   14    16
```

#### Log-scale plot: p50 latency

Latency spans four orders of magnitude between cache hit and miss. Log scale makes both visible:

```bash
$ xan plot clients p50_ms -c config -L --y-scale log --cols 50 --rows 16 -G bench-compare.csv
```
```
54.598┼p50_ms   │     │    │   ⣀⣀⣀⣀⣀⡠⠤⠤┌───┼─────┐
      │    │    │     │⣀⡠⠤⠒⠊⠉⠉⠉ │     ││no-cache │
      │    │    ⢀⣀⠤⠤⠒⠊⠉    │    │     ││cache-hit│
7.3890┼───⢀⣀⠤⠔⠒⠉⠁─────┼────┼────┼─────┼└───┼─────┘
      │  ⠈⠁│    │     │    │    │     │    │      
      │    │    │     │    │    │     │    │      
     1┼────┼────┼─────┼────┼────┼─────┼────┼──────
      │    │    │     │    │    │     │    │      
      │    │    │     │    │    │     │    │      
0.1353┼────┼────┼─────┼────┼────┼─────┼────┼──────
      │    │    │     │    │    │     │⣀⣀⣀⣀⣀⣀⣀⠤⠤⠤⠤
      │    │    │  ⣀⣀⣀⡠⠤⠤⠤⠔⠒⠒⠒⠒⠒⠉⠉⠉⠉⠉⠉⠉    │      
0.0183┼  ⠠⠤⠔⠒⠒⠒⠊⠉⠉⠉   │    │    │     │    clients
      └────┼────┼─────┼────┼────┼─────┼────┼─────┼
     0     2    4     6    8   10    12   14    16
```

#### Sparkline: cache hit vs miss

A compact side-by-side comparison of throughput:

```bash
$ echo "config,req_s" > bench-spark.csv
$ echo "no-cache,283.61" >> bench-spark.csv
$ echo "cache-hit,123456.78" >> bench-spark.csv
$ xan spark req_s -c config --cols 60 -W15 --show-numbers bench-spark.csv
```
```
Displaying column-wise series of req_s
Y axis ranging from 283.61 to 123,456

req_s ▁▁▁▁▁▁▁▁▁▁▁▁▁▁▁▇▇▇▇▇▇▇▇▇▇▇▇▇▇▇
          283.61         123,456    
         no-cache       cache-hit   
```

#### Full pipeline: benchmark → CSV → visualize

```bash
# 1. Run benchmark with CSV output
redis-benchmark -p 6379 -q --csv -c 16 -P 1 -n 2000 EMB minilm "hello world" > bench-raw.csv

# 2. View structure
xan header bench-raw.csv

# 3. Compute stats
xan stats bench-raw.csv

# 4. Build comparison across configurations
echo "config,clients,req_s,p50_ms" > bench-compare.csv
echo "no-cache,16,417.01,31.12" >> bench-compare.csv
echo "cache-hit,16,512345.67,0.031" >> bench-compare.csv

# 5. Plot
xan plot clients req_s -c config -L bench-compare.csv
xan plot clients p50_ms -c config -L --y-scale log bench-compare.csv
```

## Twin EMB.MULTI (inference-performance change)

The dominant production workload is `EMB.MULTI` with **two models and the same input text**
(`EMB.MULTI siglip2 "<t>" minilm "<t>"`).

The historical Apple M4 run used 16 clients and 3,000 requests, with reply caching
enabled. It passed `__rand_int__` literally because it did not enable
`redis-benchmark` randomization. Neither the reported speedup nor the execution
matrix below verified per-model cache misses. These numbers are historical
only, not evidence of a cold inference speedup or a basis for choosing an ONNX
layout.

### Historical before / after (SigLIP2 int8 + MiniLM fp32)

| Metric | HEAD baseline | With change (sequential, intra=cores−2) | Δ |
|--------|---------------|------------------------------------------|-----|
| Throughput | 8,400–8,900 req/s | **68,000–75,000 req/s** | **≈ 8×** |
| p50 | 0.111 ms | 0.135 ms | ≈ same |
| p99 | 0.295 ms | 0.367 ms | ≈ same |
| max tail | 330 ms | ~11 ms | **30× lower** |

The historical baseline used pre-change code, a 1 ms batching window and
parallel execution. Throughput and latency alone do not identify inference
runs.

### Historical execution-mode × intra-thread matrix (post-change)

This sweep pinned `intra_op_threads` under the default `cpu_budget: auto`.
Cache service was unverified, so it does not establish either setting's effect
on cold inference.

| execution_mode | intra_op_threads | Req/s |
|----------------|------------------|-------|
| sequential | 1 | 49,180 |
| sequential | 4 | **75,000** |
| parallel | 1 | 47,619 |
| parallel | 4 | 71,429 |

### Pooling / post-processing kernels (dim 768 mean-pool; pre-pooled extraction)

| Kernel | Before | After |
|--------|--------|-------|
| Mean-pool, batch=1 | 12,708 ns/op | 7,559 ns/op (1.68×) |
| Mean-pool, batch=4 | 35,956 ns/op | 22,233 ns/op (1.62×) |
| Pre-pooled extraction, batch=1 (768-d, normalize) | — | 1,308 ns/op |

The mean-pool/L2 results are **bit-identical** to the pre-change scalar code (SIMD
`AddFloat32s` accumulation preserves per-dimension, per-token summation order); the fast
path replaces per-row allocations with a single buffer and per-element byte marshalling
with `unsafe.Slice` memmove views.

### Retrieval-correctness gate (int8 vs fp32, `cmd/emb-verify-performance`)

```
$ go run ./cmd/emb-verify-performance 127.0.0.1:16383 siglip2 siglip2fp32
model A: siglip2 | model B: siglip2fp32
docs=30 queries=5
pairwise cosine mean=0.999216 min=0.998598
nDCG@10 retention (B ranking vs A ranking) = 1.0000
PASS
```

`siglip2` int8 (`text_model_int8.onnx`) retains 0.9992 mean cosine vs the fp32 model with
identical top-10 ranking (nDCG 1.0) — comfortably inside the ≥ 0.99 / ≥ 0.95 gates.

### Reproduce with fresh baselines

Inside `nix develop`, with the SigLIP2 int8 export at
`models/siglip2/text_model_int8.onnx`, its tokenizer, and MiniLM installed:

```bash
just build
ORT_LIB="${DYLD_LIBRARY_PATH:-${LD_LIBRARY_PATH:-}}" # use the ONNX Runtime directory
ORT_LIB="${ORT_LIB%%:*}" bash bench/tune-execution.sh
```

Each row reports a checked `cold`, `warm` or `fixed-no-cache` cell. Cold twins
use fresh texts with identical bytes on both legs. Warm twins replay a corpus
already populated for both models. The fixed control repeats one text with the
reply cache disabled. The driver validates both blobs and checks each model's
cache-hit, pool-request and run deltas before publishing a row. Setup is not
timed. Invalid cells fail the sweep.

For a small check with MiniLM/BGE, first run `just download-model` and
`just download-model Xenova/bge-small-en-v1.5 ./models/bge`. Set `TUNE_MODELS` to
a YAML file containing `models:` with two entries, each with explicit `onnx`,
`tokenizer` and `dim: 384` (paths relative to repo root). For example:

```bash
TUNE_MODELS=/path/to/pair.yaml ORT_LIB="${ORT_LIB%%:*}" \
  MODES=parallel INTRAS=4 N=17 C=3 PIPELINE=8 bash bench/tune-execution.sh
```

MiniLM/BGE are proxies, not the operator's exports. Compare revisions using the
same corrected driver, models, host and workload settings; record fresh runs on
both revisions instead of comparing against the historical tables.

## Scripted models: dispatch, thread budget and spinning (GLiNER2)

Reference host: Apple M4, 10 cores, 24 GB, macOS 26.6.2. Corpus:
`bench/script/gliner-corpus.txt` (36 texts). The shape and profile runs below
use the shape harness's default five labels (`PERSON ORG PRODUCT LOCATION
EVENT`); the A/B matrix uses `run.sh`'s default eight (`… FEATURE CURRENCY
DATE`). Reply cache off. The baseline is the pre-change binary built at `HEAD`;
the candidate is this change. Measured with
`just bench-script <base-bin> <cand-bin>`, which runs `cmd/evalbench`
interleaved and fails on any reply difference.

With `intra_op_threads` unset, `script_workers` sessions divide the cores−2
budget, each session defaults to 4 concurrent callers, and spinning is off
while a session is shared (see `script_callers_per_session` / `allow_spinning`).
Policy: measured under the default `cpu_budget: auto`; a row that pins
`intra_op_threads` keeps that width, because an explicit width is never replaced
by the budget.

| `script_workers` | binary | serial p50 | c=4 p50 | c=8 p50 | c=8 p99 | c=8 req/s |
|---|---|---|---|---|---|---|
| 1 (unset default) | baseline | 15.3 ms | 57.8 ms | 116.0 ms | 128.5 ms | 68.7 |
| 1 | candidate | 15.5 ms | 28.1 ms | 57.5 ms | 65.4 ms | 137.8 |
| 2 (recommended) | baseline | 20.6 ms | 97.4 ms | 193.9 ms | 314.2 ms | 40.5 |
| 2 | candidate | 15.1 ms | 29.0 ms | 49.4 ms | 105.8 ms | 145.5 |
| 4 | baseline | 21.3 ms | 135.7 ms | 218.3 ms | 528.1 ms | 33.4 |
| 4 | candidate | 21.3 ms | 31.7 ms | 49.3 ms | 97.9 ms | 149.4 |
| 8 (= 8×1) | baseline | 21.4 ms | 151.1 ms | 276.9 ms | 652.7 ms | 28.0 |
| 8 | candidate | 35.0 ms | 37.7 ms | 55.3 ms | 74.4 ms | 141.6 |

- Replies are byte-identical for every layout and every concurrency level.
- **Out of the box** (`script_workers` and every other knob unset → 1 session ×
  8 threads, 4 callers, spinning off) the candidate runs 137.8 req/s at c=8
  with p99 65 ms, up from 68.7 req/s / 129 ms, serial p50 within 2%.
- **2×4 is the recommended layout**: serial p50 15.1 ms, c=4 p50 29.0 ms,
  c=8 p99 105.8 ms (≤ 110 ms), 145.5 req/s. It beats the old 4×2 default
  (`script_workers: 4`, `intra_op_threads` unset) at 3.5–4.5× the throughput.
- 8×1 has the best tail (74 ms) and c=16 throughput (157 req/s) but the worst
  serial p50 (35 ms); 2×4 balances both.

### Traffic-shaped autotuning

The runtime controller classifies each scripted model's traffic and adapts the
per-session concurrency allowance within the configured cap: it expands straight
to the cap on the first `throughput` window and halves only after ten
consecutive `latency` windows, so a burst never queues behind a low allowance
and a short serial lull never starves the next burst. Driven with
`SHAPE=mixed PHASE=12s BURST=8 just bench-shape` (GLiNER2, `script_workers: 4`):

| phase | concurrency | req/s | classified | allowance |
|---|---|---|---|---|
| serial | 1 | 48.0 | `idle` | 4 → 2 |
| burst | 8 | 149.1 | `saturated` | 2 → 4 |
| serial | 1 | 47.0 | `latency` | 4 → 2 |

The burst window reached the CPU-saturation gate after expanding, so the
controller held at the cap and would log a provisioning recommendation rather
than growing past it (more concurrency cannot create CPU). The serial phases
halve the allowance after ten latency windows; idle windows hold.

#### The control loop, sampled per second

Sampling `EMB.INFO gliner2` once a second while
`SHAPE=mixed PHASE=15s BURST=8 WORKERS=4 just bench-shape` drives the phases
(five labels, `script_workers: 4`, so the cap is 4):

| t | class | inflight | allowance |
|---|---|---|---|
| 5 s | `latency` | 1 | 4 |
| 10 s | `latency` | 1 | **2** |
| 15 s | `latency` | 8 | 2 |
| 16 s | `throughput` | 7 | **4** |
| 17 s | `saturated` | 7 | 4 |
| 30 s | `saturated` | 1 | 4 |
| 31 s | `latency` | 0 | 4 |
| 40 s | `latency` | 1 | **2** |
| 45 s | `latency` | 8 | 2 |
| 46 s | `throughput` | 8 | **4** |
| 60 s | `saturated` | 1 | 4 |
| 61 s | `latency` | 1 | 4 |
| 70 s | `latency` | 1 | **2** |

The two cycles are identical: the allowance shrinks after ten sustained `latency`
windows, the first burst window re-expands it to the cap, and `saturated` holds
it there while `inflight` sits at the eight concurrent requests.

#### Out of the box and capacity profiles

Out of the box (`script_workers: 0`, so the pool size is auto-derived; eight
labels), two interleaved samples, `N=200`, `CONCS=1,8`:

| metric | pre-change | candidate |
|---|---|---|
| serial p50 | 18.43 / 18.04 ms | 19.21 / 18.33 ms |
| c=8 req/s | 44.7 / 59.0 | **100.5 / 112.3** |
| c=8 p99 | 704 / 140 ms | 123 / 85 ms |

Reproduce with
`WORKERS=0 CONCS=1,8 N=200 SAMPLES=2 just bench-script <base-bin> <cand-bin>`;
replies are byte-identical across both samples. The controller itself is
neutral against the static cap it replaced — with `script_workers: 4` and five
labels, `CONCS=1,8 N=150`:

| arm | c=1 req/s | serial p50 | c=8 req/s | c=8 p50 | c=8 p99 |
|---|---|---|---|---|---|
| `autotune: off` (cap fixed) | 46.9 | 21.14 ms | 150.2 | 50.74 ms | 80.68 ms |
| `capacity: auto` | 46.9 | 21.03 ms | 151.8 | 49.85 ms | 73.04 ms |
| `capacity: throughput` | 46.8 | 21.20 ms | 149.5 | 51.45 ms | 84.19 ms |
| `capacity: latency` | 49.3 | 20.16 ms | 121.6 | 65.00 ms | 75.19 ms |

Reproduce a row with `capacity: <profile>` in the generated config (the harness
reads `CAPACITY`/`AUTOTUNE`):

```bash
WORKERS=4 ARGS="PERSON ORG PRODUCT LOCATION EVENT" CAPACITY=latency AUTOTUNE=auto \
  CONCS=1,8 N=150 just bench-script <cand-bin> <cand-bin>
```

`auto` and `throughput` match the fixed-cap arm within noise; `latency` buys
~5% on serial p50 for ~20% of burst throughput, which is the trade the profile
names. The controller's own contribution is adaptation, not throughput.

#### Guardrails

The same runs assert the safety properties:

- **Reply identity** — `run.sh` interleaves the two binaries, dumps
  request-ordered replies, and exits non-zero on any difference; both out-of-the-box
  samples report `OK: replies identical`.
- **Ruby client** — `gems/emb`'s suite passes against the adaptive server
  (203 examples, 0 failures) with `EMB.READY` answering `+OK`.
- **CPU gate** — entering `saturated` logs one provisioning recommendation per
  model (`… script inference is CPU-saturated; consider raising script_workers
  or intra_op_threads`) and the allowance holds instead of growing.
- **Kill switch** — `autotune: off` pins the allowance at the configured value.

### Unbatched embedding pool (siglip2)

siglip2 `text_model_int8.onnx`, fixed `max_length: 64`, `preload: true`,
`batching: {timeout: 0}`, 4 workers × 2 threads. Baseline vs candidate, EMB on
the same corpus:

| concurrency | binary | p50 | p90 | p99 | req/s |
|---|---|---|---|---|---|
| 1 | baseline | 31.73 ms | 31.84 ms | 32.38 ms | 31.4 |
| 1 | candidate | 31.73 ms | 31.82 ms | 32.09 ms | 31.5 |
| 8 | baseline | 107.22 ms | 130.32 ms | 144.04 ms | 74.8 |
| 8 | candidate | 105.19 ms | 114.04 ms | 117.38 ms | 75.1 |
| 16 | baseline | 218.11 ms | 260.47 ms | 282.58 ms | 73.9 |
| 16 | candidate | 219.74 ms | 228.34 ms | 242.00 ms | 72.4 |

Serial is unchanged and embeddings are byte-identical; p99 improves 18% at c=8
and 14% at c=16, so the work-conserving pool is kept.

## Client-side (Ruby)

The Ruby benchmarks run the end-to-end harness against live server(s) via
`just bench-ruby` (one node) or `just bench-ruby-multi` (two nodes) —
`gems/emb/bench/bench.rb` — and measure request handling from the client's
perspective: requests/sec, p50/p99, and an overhead ratio
`(per-embed e2e − warm inference baseline) / baseline`. One scenario per
execution mechanism of the gem's `lazy` mode:

| scenario | client mechanism | wire shape |
|----------|------------------|------------|
| `eager` | `lazy: false` (default) | one `EMB` per embed |
| `multi` | `lazy: :multi` | deferred calls coalesced into one `EMB` (single model) / `EMB.MULTI` (mixed) |
| `batch` | `lazy: :batch` | deferred calls flushed as **concurrent** chunk shares |
| `pipelined` | raw RESP pipelining | one packet per burst |
| `threaded` | `eager` from N threads | N concurrent sessions |
| `eager-2node` / `batch-2node` | `url` array | round-robin / concurrent fan-out across two instances |

A stability gate measures inference p50/p99 under synthetic parse-heavy load
(many-arg `EMB.MULTI` with unknown models) and fails when
`p99_with_load / p99_idle > 1.5` (storm > 1.75).

### Reference run (6 app CPUs, two nodes, fixed harness)

Two `bench-cpu-partition.yaml` servers on :16379/:16380 under `just
bench-ruby-multi` (app partition split 3+3, bench partition 4), 200 texts × 4
rounds, pool 5. Validated 2026-09-04 post-merge (lazy-execution-modes; eager rows reuse one
client per round since CodeRabbit review — client construction is excluded from
timing, which alone moved eager from 526 to 736 req/s). Warm
inference baseline: **1.857 ms**.

| Scenario      | Embed | per-embed | req/s | p50    | p99    | overhead |
|---------------|-------|-----------|-------|--------|--------|----------|
| eager         | 800   | 1.358 ms  | 736.2 | 1.261  | 2.890  | −26.9%   |
| multi         | 800   | 0.570 ms  | 1753.2| 0.582  | 0.591  | −69.3%   |
| batch         | 800   | 0.637 ms  | 1571.0| 0.639  | 0.652  | −65.7%   |
| pipelined     | 800   | 1.295 ms  | 772.5 | 1.324  | 1.365  | −30.3%   |
| threaded      | 800   | 0.898 ms  | 1113.6| 3.075  | 8.349  | −51.6%   |
| eager-2node   | 800   | 2.914 ms  | 343.1 | 1.903  | 9.724  | +56.9%   |
| batch-2node   | 800   | 0.641 ms  | 1561.2| 0.643  | 0.715  | −65.5%   |

Round-trip checks pass: eager = 5 `EMB`; multi = 1 `EMB` (single-model scope);
batch = 3 concurrent `EMB` shares (batch_size 2); mixed-model scope = 1
`EMB.MULTI` ✓.

- **Coalescing wins latency on one node**: `multi`/`batch` run at ~0.53 ms per
  embed — a packed batch on the server — with p50 ≈ p99 (no tail). `batch`
  (concurrent shares) is within noise of `multi` (single packed batch) at idle;
  its win is distributing load under concurrency.
- **Eager round-robin across two nodes is the wrong tool**: `eager-2node` pays
  +57.6% — each node gets half the app CPUs (3+3 vs 6) and per-call rotation
  doubles the chance of landing on the busy one. The url array earns its keep
  in `batch-2node`: concurrent shares fan out across both nodes (−59.3%
  overhead, p99 0.92 ms) instead of serializing.
- **Threaded keeps server-side session thrash**: 883 req/s best aggregate,
  13 ms p99 (10-session contention), consistent with prior runs.

**Stability gate:** idle p99 50.0 ms → constant parse load 70.5, **constant ratio
1.41 PASS** (≤ 1.5); request storm (2 workers × 400 pairs) p99 69.7, **storm ratio
1.40 PASS** (≤ 1.75). Under a partition the storm gate passes; unpartitioned
macOS runs historically showed client-side contention (see Notes).

### Evidence-based client decisions

**Out-of-the-box client config:** the `emb` gem ships *eager* execution (`lazy: false` —
one `EMB` per embed), `pool: 5`, and the pure-Ruby RESP driver. Coalescing
(`lazy: :multi`) and concurrent fan-out (`lazy: :batch`, optional `url` array for
multiple instances) are opt-in via `Emb.configure` — see the mechanism table above
for what each buys (`EMB_URL` remains the only env var; full usage in the gem
README). The results below are the rationale.

- **Pool default stays 5.** Sweep {1,2,4,8,16}: single-connection regimes move ≤10%
  (eager 104→116 req/s), threaded moves ~25% but keeps poor p99 across all sizes
  (server-side 10-session thrash, not the pool). Small pools are fine for
  inference-bound workloads; tune via `Emb.setup(pool:)`.
- **Pure-Ruby driver stays default.** `driver: :hiredis` wins only the all-round-trip
  eager path (+12% req/s) and is ~neutral for batched/pipelined/threaded — below the
  15% gate. Enable per-deployment with `Emb.setup(driver: :hiredis)` + `require
  "hiredis-client"`.
- **Pipelining: document the pattern, ship no new API.** The raw
  `pool.with { conn.pipelined { ... } }` expresses eager-burst pipelining
  (p50 ~7.4–7.9 vs ~8.3–8.6 ms) with no convenience method.

### Connection-pool tail latency (work-conserving selection)

The 0.4.0 `RoundRobinPool` assigned each command a fixed connection index and then
blocked on that connection's mutex, so with more commands in flight than pool
connections a command could wait behind a slow inference while another connection
was free — a p90-only regression versus 0.3.0's `connection_pool`, which woke a
waiter when *any* connection was returned. Selection is now work-conserving: a
command takes the next available connection, and a released connection returns to
the tail of the free queue (sequential rotation unchanged).

Model-free gate (no server or downloaded model needed):

```bash
just bench-pool-gate
```

`bench/repro/pool-hol/` runs the real client through the shared repro mock
(`bench/repro/client-timeout/mock_server.rb`, slow-reply fraction) with 10
threads over a `pool: 5` client (3000 calls). Threshold: **p90 ≤ 50 ms** (the
slow reply is 150 ms, so the two regimes are far apart). Reference run (mock
server, no emb model):

| selection | p50 | p90 | p99 | gate |
|---|---|---|---|---|
| work-conserving | 7.6 ms | **7.8 ms** | 160 ms | PASS |
| legacy fixed-index (0.4.x) | 7.8 ms | **160.3 ms** | 334 ms | FAIL |

The p90 now matches the 0.3.0 work-conserving baseline while keeping the
connection-level load-balancer fan-out that motivated round-robin.

## Fleet under load: `emb-stress` against two nodes

One `emb-stress` run against a fleet of two `emb` nodes, with `emb-top` watching
the same fleet. The figure on the documentation surface is drawn from this
record, and every value it draws appears below with the machine, the fleet and
the command that produced it. Re-record the whole thing with
`just website-stressviz`.

<!-- stressviz:begin -->
**Machine.** Darwin 25.6.0 arm64, 10 CPUs, recorded 2026-10-16.

**Fleet.** 2 endpoints from `website/tools/topviz/models.yaml` (minilm, bge-small, jina-small, e5-small), both loopback, one per address family of `localhost`, each preloaded with `cache: 256MB`.

**Method.** One `emb-stress` run: closed-loop levels, 12s held per level with the leading 4s discarded, seed 3, generated word-length classes. An `emb-top -node localhost -frames -interval 1s` sidecar watched the same fleet for the run's duration; the sizing lines below are its own.

**Invocation.** `./bin/emb-stress -config website/tools/topviz/models.yaml -target localhost -levels 1,2,4,8 -dwell 12s -warmup 4s -seed 3` (`just website-stressviz`), recorded f08391a.

**Fleet, per level** — the table the figure draws:

| level (workers per endpoint) | offered req/s | completed req/s | p50 | p95 | p99 | errors |
|---|---|---|---|---|---|---|
| 1 | 28.5 | 28.5 | 78.7ms | 137.7ms | 139.3ms | 0 |
| 2 | 36.1 | 36.1 | 107.5ms | 213.9ms | 220.0ms | 0 |
| 4 | 53.1 | 53.1 | 138.1ms | 280.1ms | 322.3ms | 0 |
| 8 | 53.9 | 53.9 | 290.1ms | 490.3ms | 585.4ms | 0 |

**[::1]:6379** — level 1 14.2 req/s, p95 137.9ms; level 2 18.0 req/s, p95 210.9ms; level 4 26.2 req/s, p95 280.1ms; level 8 26.6 req/s, p95 490.3ms

**127.0.0.1:6379** — level 1 14.2 req/s, p95 137.7ms; level 2 18.1 req/s, p95 214.3ms; level 4 26.9 req/s, p95 280.6ms; level 8 27.2 req/s, p95 491.2ms

**Shares.** [::1]:6379 offered 50%, served 50%; 127.0.0.1:6379 offered 50%, served 50%. The offered share is the run's own split (the endpoints are divided evenly, which is the point of the comparison); the served share is each endpoint's completed work of the fleet's.

**`emb-top`'s sizing lines during the run.**
- poll 2: `[::1]:6379: take work off the model — bge-small: runs hold 100% of the uncached tail (p95 138.5ms) (its tail is`
- poll 4: `[::1]:6379: take work off the model — bge-small: runs hold 100% of the uncached tail (p95 138.8ms) (its tail is`
- poll 5: `[::1]:6379: take work off the model — bge-small: runs hold 100% of the uncached tail (p95 141.2ms) (its tail is`
- poll 7: `[::1]:6379: take work off the model — bge-small: runs hold 100% of the uncached tail (p95 138.9ms) (its tail is`
- poll 13: `[::1]:6379: take work off the model — bge-small: runs hold 100% of the uncached tail (p95 216.4ms) (its tail is`
- poll 17: `[::1]:6379: take work off the model — bge-small: runs hold 100% of the uncached tail (p95 219.7ms) (its tail is`
- poll 24: `[::1]:6379: take work off the model — bge-small: runs hold 99% of the uncached tail (p95 217.7ms) (its tail is 9`
- poll 25: `[::1]:6379: take work off the model — bge-small: runs hold 95% of the uncached tail (p95 279.9ms) (its tail is 9`
- poll 26: `[::1]:6379: take work off the model — bge-small: runs hold 90% of the uncached tail (p95 317.1ms) (its tail is 9`
- poll 27: `[::1]:6379: take work off the model — bge-small: runs hold 87% of the uncached tail (p95 317.1ms) (its tail is 8`
- poll 28: `[::1]:6379: take work off the model — bge-small: runs hold 84% of the uncached tail (p95 295.3ms) (its tail is 8`
- poll 29: `[::1]:6379: take work off the model — bge-small: runs hold 82% of the uncached tail (p95 324.2ms) (its tail is 8`
- poll 30: `[::1]:6379: take work off the model — bge-small: runs hold 80% of the uncached tail (p95 324.2ms) (its tail is 8`
- poll 31: `[::1]:6379: take work off the model — bge-small: runs hold 78% of the uncached tail (p95 324.2ms) (its tail is 7`
- poll 32: `[::1]:6379: take work off the model — bge-small: runs hold 76% of the uncached tail (p95 317.1ms) (its tail is 7`
- poll 33: `[::1]:6379: take work off the model — bge-small: runs hold 75% of the uncached tail (p95 317.1ms) (its tail is 7`
- poll 34: `[::1]:6379: take work off the model — bge-small: runs hold 74% of the uncached tail (p95 317.1ms) (its tail is 7`
- poll 35: `[::1]:6379: take work off the model — bge-small: runs hold 72% of the uncached tail (p95 324.2ms) (its tail is 7`
- poll 36: `[::1]:6379: take work off the model — bge-small: runs hold 72% of the uncached tail (p95 322.1ms) (its tail is 7`
- poll 37: `[::1]:6379: take work off the model — bge-small: runs hold 70% of the uncached tail (p95 345.8ms) (its tail is 7`
- poll 38: `[::1]:6379: take work off the model — bge-small: runs hold 70% of the uncached tail (p95 388.0ms) (its tail is 7`
- poll 39: `[::1]:6379: take work off the model — runs hold 69% of the uncached tail (p95 413.1ms) (its tail is 69% run wait`
- poll 40: `[::1]:6379: take work off the model — runs hold 68% of the uncached tail (p95 507.6ms) (its tail is 68% run wait`
- poll 41: `[::1]:6379: take work off the model — runs hold 67% of the uncached tail (p95 507.6ms) (its tail is 67% run wait`
- poll 42: `[::1]:6379: take work off the model — runs hold 67% of the uncached tail (p95 523.2ms) (its tail is 67% run wait`
- poll 43: `[::1]:6379: take work off the model — runs hold 66% of the uncached tail (p95 523.2ms) (its tail is 66% run wait`
- poll 44: `[::1]:6379: take work off the model — runs hold 66% of the uncached tail (p95 523.5ms) (its tail is 66% run wait`
- poll 45: `[::1]:6379: take work off the model — runs hold 65% of the uncached tail (p95 523.5ms) (its tail is 65% run wait`
- poll 46: `[::1]:6379: take work off the model — runs hold 65% of the uncached tail (p95 526.0ms) (its tail is 65% run wait`
- poll 47: `[::1]:6379: take work off the model — runs hold 64% of the uncached tail (p95 526.0ms) (its tail is 64% run wait`
- poll 48: `[::1]:6379: take work off the model — runs hold 64% of the uncached tail (p95 527.0ms) (its tail is 64% run wait`

**Capture.** `docs/assets/stressviz-1261d8dd.gif` — the run's own output, rendered.
<!-- stressviz:end -->

## Startup calibration and process budget

The seeded local harness measures an in-process server end to end. It reports
the registry's actual session and thread layout; it is not a test of the CLI's
`cpu_budget: auto` and startup calibration. See
[configuration](docs/configuration.md#startup-calibration) for those controls.

```bash
just download-model
just download-model Xenova/bge-small-en-v1.5 ./models/bge
just bench-inference                            # 10 pairs/s for 2s per case
just bench-inference 10 2 both 1,4,8,16          # rate, seconds, load, in-flight ceilings
```

The four modes are one MiniLM `EMB`, serial `EMB` pairs, parallel `EMB` pairs,
and one real same-text `EMB.MULTI`. All use the same seeded short/typical/long
mix. Models are exercised and the warm corpus is fully primed before timing
and sampling counters; the cold inputs use fresh identifiers. Fixed-rate load
is open-loop and records drops when the in-flight ceiling is full. That
ceiling is not achieved concurrency. Use the separate closed-loop saturation
mode to investigate capacity; a successful fixed-rate pass does not establish
capacity above its offered rate.

The JSON report is `bench-out/inference/inference.json` (set `EMB_BENCH_OUT` to
preserve separate samples). It reports completed pairs/s, successful command
and pair p50/p95/p99, offered/completed/dropped/errored work, cache probes,
inferred rows, runs, and effective model layouts. A pair only completes after
every command returns a complete, correctly sized embedding. In a valid pass,
per-model pool requests count inferred rows, not cache misses or ONNX runs.
One run can serve multiple rows, and a miss can be probed more than once.
Invalid passes retain diagnostics but cannot substantiate a speedup. A warm
pass must have zero rows and runs; a cold pass must have zero hits. CPU per
inferred row is unavailable on a zero-row or unattributable pass.

CPU includes user and system time for both client and server, including native
work. Go allocation deltas cover both and omit native allocations. RSS
includes native memory and is sampled before offers and after drain, not at
peak. Use separate-process measurements to substantiate server-only savings.
MiniLM/BGE are reproducible proxies; unqualified-host results are exploratory,
not production baselines or absolute regression gates.

### Cached `EMB.MULTI` dispatch

For one or two hot models, use the default BLOB format unless the consumer
needs decimals. The comparison below used the same 384-dimensional MiniLM/BGE
pair with a 64 MB cache and 16 prewarmed keys. Each of five pairs on Darwin
ARM64 sent 4,096 commands per arm over loopback, alternating order and repeating
the original immediately beside itself to estimate noise. Every measured pass
had 8,192 cache hits, zero misses or errors and identical replies. The driver
was `CorpusReplay.run` from `bench/fargate/load.rb`. CPU is server user plus
system time, not Ruby time. These are exploratory figures, not a baseline.

| Clients / pipeline | Original → new commands/s (median) | Paired rate change / A/A band | Server µs/command (median) | Paired CPU change / A/A band |
|---|---:|---:|---:|---:|
| 1 / 1 | 32,806 → 36,002 | +9.7% / 1.8% | 24.93 → 21.59 | −13.4% / 1.8% |
| 8 / 1 | 63,528 → 67,546 | +6.7% / 3.4% | 28.50 → 21.51 | −26.5% / 1.4% |
| 8 / 8 | 178,219 → 199,367 | +17.5% / 26.7% | 11.38 → 5.60 | −47.9% / 18.2% |

CPU improved in every pair. Pipelined throughput did not clear noise.
`go test ./internal/server -run '^$' -bench '^BenchmarkMultiDispatchCached$' -benchmem`
isolates the handler and BLOB encoder without TCP. In three 150 ms samples,
two cached pairs fell from 2,466 to 916 ns/command and 16 to 11 allocations.

With caching disabled the same dispatch comparison stayed inside the unchanged
CPU bands for shuffled (+1.0%), short (+0.4%) and serial (−1.2%) traffic.
In a separate ONNX experiment, retaining at most 2 MiB of output backing
reduced shuffled Go allocation bytes by 92%, but CPU fell only 0.4% and rate
rose 1.3%, both inside noise. The server does not retain this extra memory.

### Ruby text packing and telemetry

Run `cd gems/emb && bundle exec ruby bench/text_packing.rb` against a dedicated
cacheless MiniLM fp32 server on `127.0.0.1:27531`, preloaded with `max_length: 128`,
one eight-thread worker and a 1 ms / 32-request window. The benchmark measures
two full scopes per sample, including output reconstruction, with five alternating
pairs and adjacent unchanged controls. Every row matched the unpacked baseline
in its original position, including repeated rows. Darwin ARM64 exploratory data:

| Work per scope | Wall ms (medians) | Server CPU ms (medians) | Paired CPU reduction / A/A band |
|---|---:|---:|---:|
| Group 20/128-token calls, two commands | 58.15 → 34.67 | 331.88 → 214.34 | 41.4% / 2.8% |
| Same client grouping on experimental server splitter | 53.61 → 34.58 | 354.38 → 211.51 | 41.0% / 3.2% |
| Deduplicate two deferred calls | 23.02 → 9.27 | 146.71 → 41.23 | 72.0% / 11.8% |
| Deduplicate one eager call | 26.77 → 9.03 | 149.74 → 40.43 | 73.0% / 3.7% |

Compare **within** rows. The server splitter cannot divide either four-text
command. Client grouping held real work at 592 tokens; both duplicate cases
sent two distinct texts instead of eight (416 → 104 tokens) in one command.
These fixtures are not a guarantee for other token lengths: only opt in after
checking the model against representative batch compositions.

Separately, registering 512 distinct deferred texts without forcing the scope
took 12.17 → 0.63 ms without the OpenTelemetry API, 12.03 → 0.98 ms with the
API but no SDK (Ruby 3.4.9, five-sample medians). With the API absent, the
eager telemetry wrapper alone fell from six allocated objects per call to zero.

### Choosing a short-text worker layout

For sustained parallel traffic, compare `batching.timeout: 0`, `workers: 4`,
`intra_op_threads: 2` with batching at 1 ms and one eight-thread session.
Keep `cpu_budget: 8` and spinning off in both. These MiniLM fp32 medians are
from five alternating, cache-disabled passes on Darwin ARM64 with the same
verified bytes, 96 short or 24 long requests per pass, pipeline depth one.
Worker pools also require memory for more sessions. Do not infer that a
parallel short-text setting wins for serial or variable-length clients.

| Tokens | Clients | Batched → worker requests/s | Batched → worker p95 ms |
|---:|---:|---:|---:|
| 12 | 1 | 668 → 606 | 1.62 → 1.71 |
| 12 | 8 | 1,073 → 1,746 | 7.72 → 4.82 |
| 128 | 1 | 118 → 60 | 8.60 → 16.96 |
| 128 | 8 | 138 → 152 | 58.59 → 52.85 |

### Mixed-length padding replay

Build the same server test fixture on each revision (including the replay
driver and raw slot counters). Run from the repository root inside `nix develop`
with the local MiniLM and BGE files. Use distinct output names:

```bash
just bench-host-check -json
shasum -a 256 models/{minilm,bge}/{model.onnx,tokenizer.json}
go test -c -o /tmp/base.test ./internal/server
ruby bench/padding.rb /tmp/base.test control > /tmp/control.jsonl
# After changing the dispatch policy:
go test -c -o /tmp/policy.test ./internal/server
ruby bench/padding.rb /tmp/base.test /tmp/policy.test > /tmp/policy.jsonl
ruby bench/padding_report.rb /tmp/control.jsonl /tmp/policy.jsonl
```

`control` runs adjacent unchanged pairs followed by the same binary with a
128-token cap. The policy comparison alternates order for five pairs. `COUNT`
(default 24, a multiple of 24), `PAIRS` (at least five) and `CELLS` (comma-separated)
select the replay. Use `COUNT=96` or more for longer samples. The driver prints
the actual layouts, corpus digest and per-client length counts to stderr.
Eight clients each own a contiguous slice. Aligned clients cycle through
8/40/160 words plus two identifier words, staggered clients start at different
phases and shuffled clients share a seeded global permutation. Short and long
are uniform controls. Serial uses one connection, single uses MiniLM only and
multi-text sends three rows per MiniLM command. Other cells send
the same text to both models in `EMB.MULTI`, pipeline depth one.

The driver compares every timed pass, including the unchanged arm, against
untimed one-text-at-a-time replies from the baseline. This also checks each
row of multi-text commands. It checks complete replies, model requests and
real token totals. Startup requires cache disabled, CPU execution,
passed determinism, one eight-thread session per model, spinning off, a shared
budget of 16 and 1 ms / 32-request windows. Warmup is excluded. The control
socket samples cumulative model counters and Go allocator totals outside each
timed pass; allocation deltas include snapshot overhead, not native allocations.
Slots are exact, not derived from rounded padding efficiency. Rates are completed
commands/s, CPU is server ms/command, latency is client ms, RSS is end-of-pass
MiB. Compare corresponding pairs, using the largest absolute unchanged paired
delta for each metric and cell as its noise band.

Keep the odd-length correctness control separate. The original CPU server
passed its startup probe but changed bytes for 13- and 45-token rows padded
to 128. A timed comparison rejects that baseline before reaching the
candidate. Instead, use the original server only for single-text references:

```bash
ITERATIONS=5 ruby bench/padding.rb --verify /tmp/base.test /tmp/policy.test
```

This checks both models, forward and reversed multi-text commands, repeated
and varied tokens, truncation, concurrent twins, and a six-run command with
no permissible padding. The default 12/44/128-token performance cells alone
cannot establish correctness on those shapes.

#### Extra-slot policy decision: not retained

On Apple M5 Pro, Darwin ARM64, Go 1.26.4, using the two fp32 model/tokenizer
pairs recorded above, the extra-slot rule reduced padding but **failed both
the CPU noise gate and the odd-length byte check**. These are exploratory
results, not a Linux reference baseline. Both arms used the same original
`EMB.MULTI` implementation. Go build IDs (base, policy):

```text
Avw2QBQUpOy4N9ul7hku/2BrPV-eX7KxjrB6b6iKt/bUOiY3euNSe2wDhEPK__/Wbcp_6Nhc6Q6l2wnWgj8
Oxzgo-Ydq9CzL4H6O47M/QFO0bEEzHa0KWHDIn8xq/yWXmThiMOXHkvbY00qNU/pflMaAo4GxRBRRJ7N6R-
```

Five pairs at `COUNT=48`, then a separate `COUNT=96 CELLS=shuffled` replay
with its own controls. Zero errors or hits in timed cells. The sorted mixed
corpus at 48 hashed to `bacd8af2365ed2011d76cb554f00758a1971b24fa073f1717bb803e1d4086459`.
Slots and runs are combined medians; paired changes use the median of ratios,
not the ratio of medians. The [full per-cell report](bench/padding-results.jsonl)
includes `[median, minimum, maximum]` for each arm, paired percent changes,
A/A bands and win counts for all metrics, including p50/p95/p99, RSS and
Go allocations per command. `a` is unchanged and `b` is the candidate.

| Cell | Rows / tokens | Slots | Runs | Commands/s change / noise | CPU change / noise |
|---|---:|---:|---:|---:|---:|
| Shuffled | 96 / 5,888 | 10,404 → 5,920 | 28 → 68 | +33.9% / 29.4% | −40.1% / 46.6% |
| Staggered | 96 / 5,888 | 10,784 → 6,088 | 28 → 60 | +57.5% / 11.2% | −39.1% / 3.8% |
| Aligned | 96 / 5,888 | 5,984 → 5,888 | 28 → 29 | −5.6% / 19.7% | −1.1% / 5.8% |
| Short | 96 / 1,152 | 1,152 → 1,152 | 28 → 29 | −0.2% / 6.2% | −1.6% / 6.0% |
| Long | 96 / 12,288 | 12,288 → 12,288 | 29 → 29 | +16.0% / 17.1% | −1.4% / 4.0% |
| Serial | 96 / 5,888 | 5,888 → 5,888 | 96 → 96 | −2.7% / 2.1% | +4.7% / 2.4% |
| Single | 48 / 2,944 | 5,596 → 3,060 | 12 → 25 | +50.7% / 21.0% | −38.2% / 22.6% |
| Multi-text | 48 / 2,944 | 5,892 → 4,884 | 4 → 8 | +24.1% / 28.7% | −9.8% / 13.4% |
| Shuffled, doubled | 192 / 11,776 | 19,748 → 12,260 | 57 → 137 | +33.6% / 29.7% | −32.6% / 44.6% |

Shuffled CPU improved in all five pairs at each size, but neither median
cleared its A/A band. At 48, more runs also meant 41% more Go allocations
despite 42% fewer allocated bytes. The separate fixed 128-token control lost
31% of aligned throughput (19.7% noise); it is not a substitute for the policy.

#### Width and runtime checks

Inside `nix develop`, `go run ./bench/width > /tmp/width.jsonl` sweeps both
models at lengths 1–128 (1 is synthetic CLS only). `hidden` and `pooled` count
unequal float32 bit patterns on real tokens and in the final embedding.
`solo` hashes the original solo vector. `same` moves the row to second place
at its own width; `tail` widens within the same group of four. `masked` pads
one row to 128; `mixed` and `last` do so in a pair in either order. `rounded`
compares rounding up to four against original solo, while `canonical` compares
the mixed result against that rounded reference.

Use `-ort-lib /absolute/path/to/library` for the sweep. For a version A/B,
set `EMB_TEST_ORT_LIB` and `CANDIDATE_ORT_LIB` to the two library paths and
pass the same test binary twice to `bench/padding.rb`. Check the reported
runtime versions. Compare builds from the same distribution: even Nix and
upstream 1.26.0 disagreed on all 256 solo hashes on this Darwin ARM64 host.

On MiniLM and BGE, padding changed **93 of 128** solo vectors per model on
each of Nix 1.26.0 and upstream 1.26.0, 1.27.1 and 1.32.0. The first observed
difference for 13 → 16 was in the first attention softmax, after identical
masked logits. Neither the equal-width nor within-tail comparison drifted.
Rounding removed composition drift in the sweep but changed those same 93
historical vectors. These are fixture results, not a portable SIMD guarantee.

Five alternating pairs with `COUNT=96 CELLS=shuffled`, 192 model rows and
11,776 real tokens per pass, gave these median paired changes on the M5 Pro.
Maximum absolute A/A changes were 15.2% for throughput and 4.4% for CPU.

| Isolated policy | Commands/s | CPU ms/command | Processed slots |
|---|---:|---:|---:|
| Equal request widths | +49.3% | −40.0% | −42.0% |
| Extra-slot rule with four-lane tail guard | +52.1% | −37.7% | −39.6% |
| Round all widths up to four | +53.8% | −37.8% | −41.2% |

None passed the compatibility gate. The first two preserved solo bytes on
the 13/45/128 single-text shuffle but failed all five mixed-length multi-text
passes, as did the unchanged server. A guard between commands cannot fix
padding inside a command. Rounding failed even in serial against historical
bytes. A startup probe crossing 13 → 21 detected both models, but switching
to unbatched workers lost 35% of short-text throughput.

Upstream 1.27.1 → 1.32.0 matched all 256 solo hashes but did not fix width
drift. Five pairs at 48 commands gave +1.4% shuffled throughput (12.9% noise),
+10.9% short-text CPU and +14.9% serial CPU. The runtime was not upgraded.
These local CPU comparisons are not Linux or CUDA evidence.

#### Candidate B with ordered multi-text splitting

On the same Darwin ARM64 fixtures, guard-only dispatch still failed the first
mixed-width command in `--verify`. Separating incompatible rows **inside**
the window passed all 50 checks, with zero cache hits or request errors.
An additional 1,536 vectors matched baseline solo bytes across ascending,
descending and shuffled lengths 3–130, with one and eight clients. CUDA
was unavailable; the host does not qualify for Linux reference measurements.
Explicit count-only windows (`max_batch_tokens: 0`) keep the prior behavior
and do not get the width guard.

Five pairs alternated baseline, baseline repeat, guard, full implementation
and the reverse order. For the 96-command shuffle the full implementation
gained 44.1% throughput, inside the 46.1% A/A band, so the shuffle was
extended to 192 commands with fresh controls. Staggered used 96 commands;
other cells used 48 input texts. Go build IDs, in stage order:

```text
llj6tzFE3-deYLjeEWRH/ZtoWdJZ5y8FY8iGFRhaG/MdW0mzyGju4FvXjwgkBm/cAlP9Ib7ACre-pURzCI1
MtFtBSmOVoEuBsDOPPOK/KTdGZtOKnuJoVZbeSOcH/9DjAnsUm_P3BY-spKdau/r5UimrTavTC6g8ZFCDOs
RPS3Y7SXU4pCThCEwOTv/hlqlIEieKwJraQ8_p4EH/wMz2YXpirg5pMZ7HiFn-/C9bMqC3bn7qCspJ_EdQx
```

| Cell | Rows / real tokens | Slots | Runs | Commands/s change / noise | CPU change / noise |
|---|---:|---:|---:|---:|---:|
| Shuffled | 384 / 23,552 | 39,824 → 24,900 | 115 → 254 | +50.9% / 5.0% | −33.0% / 4.0% |
| Staggered | 192 / 11,776 | 21,064 → 11,808 | 56 → 140 | +44.8% / 15.9% | −42.9% / 28.5% |
| Aligned | 96 / 5,888 | 5,984 → 5,888 | 28 → 29 | −3.7% / 34.7% | −0.5% / 10.6% |
| Short | 96 / 1,152 | 1,152 → 1,152 | 28 → 29 | +3.5% / 11.6% | −0.4% / 7.8% |
| Long | 96 / 12,288 | 12,288 → 12,288 | 29 → 30 | +4.9% / 6.7% | +1.9% / 3.3% |
| Serial | 96 / 5,888 | 5,888 → 5,888 | 96 → 96 | −7.6% / 18.8% | +1.5% / 13.8% |
| Single | 48 / 2,944 | 5,860 → 3,060 | 12 → 24 | +45.1% / 15.6% | −46.6% / 7.0% |
| Multi-text | 48 / 2,944 | 5,892 → 5,136 | 4 → 8 | +8.7% / 27.2% | −12.9% / 4.8% |

The [full report](bench/padding-split-results.jsonl) includes medians, ranges,
noise and win counts. Shuffled CPU and throughput improved in all five pairs.
Go allocation count per command rose 36.6% with more runs, while allocated
bytes fell 37.9%. On the separate 13/45/128 multi-text diagnostic, only the
full implementation matched solo in all five passes. Versus guard-only,
ordered splitting increased throughput 31.3% and reduced CPU 35.0% on that
cell. Neither incorrect arm serves as a byte reference.

The serial and multi-text latency signals warrant monitoring. At 96 input
texts, serial rate was −5.0% (25.5% noise) and multi-text CPU was −19.7%
(4.3% noise). Multi-text p95 was higher in all five pairs at both sizes:
+20.6% at 48 and +25.7% at 96, within A/A bands of 36.6% and 106.1%.
The gate passed, but these measurements do not establish latency parity.

#### Multi-text p95 follow-up

The previous 48- and 96-text cells measured **16 and 32 commands**, not
48 and 96 latency samples. Their nearest-rank p95 is the slowest and
second-slowest command, respectively. In two separate diagnostic replays
with 192 texts, the slowest four commands per pass all shared 21-row runs
at width 128. Only 48% of those slots held real tokens (weighted by tail
commands). About 37% of their combined server time was queueing, with no
CPU admission wait. There were no mandatory tail splits in those windows:
the 12/44/128 lengths are all aligned.

The batcher now groups short rows inside shared multi-text windows without
changing when the window closes. The earlier tables refer to the original
candidate B. To compare against it, build the two server test binaries as
above and run `CELLS=multi-text COUNT=384 ruby bench/padding.rb /tmp/base.test /tmp/policy.test`.
Use the same count and cell for the `control` replay.

Five alternating pairs on the M5 Pro, MiniLM, eight clients, pipeline one.
Values are median per-pass p95 in ms; changes are median **paired** ratios.
Noise is the largest absolute change between adjacent original-B passes.

| Commands per pass | Pre-B | Original B | Grouped | p95 vs B / noise | CPU vs B |
|---:|---:|---:|---:|---:|---:|
| 16 | 188.09 | 190.58 | 186.31 | −3.6% / 43.9% | −32.4% |
| 32 | 173.91 | 220.58 | 171.73 | −40.8% / 57.5% | −39.9% |
| 128 | 308.17 | 291.16 | 179.91 | −29.5% / 28.7% | −40.7% |

Only the longer comparison cleared the noise band. P95 improved in all five
long pairs against both baselines. Pooling all 640 command latencies per arm
gave 284.36 → 179.91 ms vs B. Throughput increased 52.5%, processed slots
fell 37.5%, and median runs rose from 51 to 86. Per-command Go allocations
increased 24.4% by count but decreased 37.0% by bytes. No byte mismatch,
cache hit or failed request occurred. These are local CPU results only.

In a separate 32-command control with 18 different aligned widths from
8 to 124 tokens, paired p95 dropped 28.7% (28.2% noise) and CPU dropped
29.5%. With uniform 44-token rows or similar widths of 60–72, median run
counts stayed at eight. P95 changes of +0.8% and +13.3% were inside the
respective 37.1% and 80.7% noise bands; no gain is established there.

### Cold-key collisions

Inside `nix develop`, install the MiniLM/BGE fixtures above. Build a test
binary per revision with the **same** replay driver. Run from `internal/server`
so model paths resolve. Use a new output directory for every sample:

```bash
just bench-host-check -json
shasum -a 256 models/{minilm,bge}/{model.onnx,tokenizer.json}
go test -c -o /tmp/emb-cache-a.test ./internal/server
(cd internal/server && EMB_BENCH_OUT="$PWD/../../bench-out/cache/1a" \
  /tmp/emb-cache-a.test -test.run='^$' -test.bench='^BenchmarkCacheCollisions$' -test.benchtime=1x)
```

`inference.json` records one pass per cell. Each sends 128 validated RESP2
`EMB.MULTI` twins, eight clients at pipeline depth one, one eight-thread
session per model, spinning off. The two legs have identical 40-word texts
with fixed-width identifiers. The server flushes the 64 MB reply cache and
warms the models with disjoint inputs before each pass. `eight` synchronizes
eight readers on 16 cold keys; `two` aligns pairs on 64 keys; `shuffled`
randomizes those pairs and `partitioned` keeps copies on one connection.
`unique` uses 128 cold keys; `warm` primes every key before timing; `disabled`
uses a cacheless endpoint on the same pools. CPU, RSS and Go allocations
include the in-process driver. Check per-model entry changes, zero evictions,
equal tokens per inferred row, actual layouts and completed replies.

For each model, `pool_requests + cache_hit_probes + joined` must equal
completed twins. `joined` counts successful consumers of an outstanding
result independently of the cache and pool. A waiter pays elapsed time but
does not inherit another request's execution phases. Miss probes include
the post-resolution lookup, so never use them to infer rows or joins.
`pool_runs` counts actual batches. Warm, unique, partitioned and disabled
controls must report zero joins; the ordinary inference benchmark rejects
joins too.

Compare identical cell orders on one host. First run five adjacent pairs of A
against itself: noise is the largest absolute paired delta per metric and
cell. Then alternate A/B and B/A for five pairs. Compare paired deltas,
not the difference between independent medians. Redundant rows are physical
rows minus distinct cold model/text keys, not cache miss probes. A failed
host check makes results exploratory only.

#### Local collision results

A was `868964d4b96948520f6119cd527830176d2eaa5b` with the replay driver
(no join counter; use zero on that runtime). B added concurrent miss
sharing and join accounting. Both used Go 1.26.4 on the **unqualified**
Darwin ARM64 host below, with the same four verified file digests. The
in-process models used 1 × 8 threads each, spinning off, batching at
1 ms / 32 requests / 16,384 tokens, maximum length 128, no CLI budget.
Every inferred row had 52 tokens. All 140 cells (five A/A pairs, then
five alternating build pairs, seven orders) completed all 128 twins:
17,920 commands, no drops, errors, timeouts or evictions.

Median counts per 128 commands, A → B. Hits count legs, not commands.
The last column is the median paired change in rows.

| Order | Rows | Runs | Hits | Successful joins | Δ rows |
|---|---:|---:|---:|---:|---:|
| Eight | 151 → 32 | 49 → 32 | 105 → 0 | 0 → 224 | −119 |
| Two | 241 → 128 | 76 → 79 | 15 → 0 | 0 → 128 | −113 |
| Shuffled | 134 → 128 | 46 → 43 | 122 → 122 | 0 → 6 | −6 |
| Partitioned | 128 → 128 | 38 → 38 | 128 → 128 | 0 → 0 | 0 |
| Unique | 256 → 256 | 71 → 73 | 0 → 0 | 0 → 0 | 0 |
| Warm | 0 → 0 | 0 → 0 | 256 → 256 | 0 → 0 | 0 |
| Disabled | 256 → 256 | 72 → 71 | 0 → 0 | 0 → 0 | 0 |

Median paired changes (B minus A). CPU and Go allocation deltas are per
completed twin. Latencies are whole-command milliseconds; RSS is the
post-drain process sample, not a peak.

| Order | Twins/s | CPU ms | p50 | p95 | p99 | RSS MiB | Go bytes | Go allocs |
|---|---:|---:|---:|---:|---:|---:|---:|---:|
| Eight | +717.74 | −23.969 | −32.727 | −37.914 | −37.932 | −11.27 | −96,682 | −44.98 |
| Two | +112.87 | −18.101 | −17.488 | −17.891 | −17.902 | −8.77 | −76,769 | −18.25 |
| Shuffled | +29.11 | −1.013 | −12.591 | −1.322 | −1.652 | +0.44 | −4,251 | +1.44 |
| Partitioned | +5.66 | −0.479 | −0.005 | −0.118 | −0.092 | +0.41 | +581 | −2.27 |
| Unique | +1.97 | −0.632 | −0.660 | +2.676 | +2.675 | +0.23 | +4,047 | −8.50 |
| Warm | −1,824.06 | <0.001 | +0.007 | +0.018 | +0.025 | +0.16 | +169 | +0.98 |
| Disabled | −0.20 | −0.147 | +0.003 | +0.104 | +0.116 | +0.23 | −8,588 | −0.35 |

Largest absolute A/A paired deltas, in the same units:

| Order | Twins/s | CPU ms | p50 | p95 | p99 | RSS MiB | Go bytes | Go allocs |
|---|---:|---:|---:|---:|---:|---:|---:|---:|
| Eight | 25.63 | 8.030 | 9.939 | 18.925 | 17.320 | 12.83 | 74,097 | 14.48 |
| Two | 24.94 | 10.553 | 9.315 | 37.484 | 37.538 | 15.78 | 103,633 | 9.84 |
| Shuffled | 45.43 | 7.140 | 8.570 | 24.327 | 24.338 | 19.41 | 6,830 | 14.59 |
| Partitioned | 51.45 | 4.982 | 0.641 | 24.232 | 24.144 | 19.44 | 5,404 | 9.30 |
| Unique | 10.93 | 6.939 | 19.551 | 16.252 | 15.242 | 19.38 | 7,720 | 5.21 |
| Warm | 7,002.04 | 0.009 | 0.037 | 0.045 | 0.054 | 19.34 | 520 | 1.90 |
| Disabled | 11.09 | 13.053 | 5.780 | 26.341 | 26.287 | 19.44 | 7,179 | 4.22 |

**Accept for overlapping misses.** Eight-way sharing eliminated 119 of
119 redundant rows in every pair (gate: at least 75%). CPU fell by
23.37–25.03 ms/twin, beyond noise in 5/5 pairs. Median CPU was 30.39 →
6.27 ms/twin; throughput was 188 → 902 twins/s. The two-reader CPU drop
also exceeded noise in 5/5 pairs. Shuffled and disjoint control changes
do not establish a benefit. No repeatable regression exceeded both noise
and the 5% throughput/CPU or 10% p95/RSS guard. These short runs do not
establish a tail improvement or predict production traffic.

Warm throughput and p95 each crossed a guard in one pair. Ten additional
warm-only pairs had median changes of −1,175 twins/s and −0.009 ms p95,
within noise. The short process-wide allocation samples rose by 3.00
allocations/twin in that extension. To separate this from the cost of a
hit, five alternating 300 ms `-benchmem` pairs measured the same primed
40-word keys without loading models. Both builds used 6 allocations
(792 bytes) per `processMultiPair` hit and 24 allocations (median 3,774
bytes) per complete two-model TCP command, with identical counts in
every pair.

Ten alternating `-benchmem -benchtime=350ms` pairs per cache benchmark:

| Benchmark | Median ns/op A → B | Median allocs/op A → B |
|---|---:|---:|
| `BenchmarkCacheGet` | 24.64 → 24.53 | 0 → 0 |
| `BenchmarkCacheSet` | 268.8 → 271.2 | 2 → 2 |
| `BenchmarkServerEMBCached` | 18,338.5 → 18,325.5 | 23 → 23 |
| `BenchmarkServerEMBUncached` | 25,350.5 → 25,740.0 | 49 → 49 |

Get/Set median throughput changed +0.43%/−0.88%, within the 2% limit.
A separate eight-client replay compared all 256 real-model legs to
sequential BLOB replies byte for byte, including 224 joined legs.
`just bench-plain-emb` passed 12/12 pinned-workload assertions and
`just verify-emb-multi` passed 5/5 byte comparisons. Server/script race
checks covered restored entries, partial errors, RESP2/3 and BLOB/VALUES.
Separate optional GLiNER, DINOv3 and fused-vision fixtures were absent;
the opt-in Laya int8, script budgets, autotune and Redis shutdown parity
checks were not part of this comparison.

### Exploratory inference baseline

The unchanged runtime at `b6ff71d753176824f8e5a55141251ce4a4f949ef` was run
with `isolated-single-text-pairs-v1` on Darwin ARM64. `just bench-host-check`
reported 18 scheduler/affinity CPUs, a budget of 18 and 51,539,607,552 bytes of
host memory; steal and throttling were unmeasured. The host is **unqualified**.
The in-process harness did not enable the CLI CPU budget: both models selected
one session with 16 intra-op threads and spinning enabled. Batching was
1 ms / 32 rows / 16,384 tokens; maximum sequence length was 128. The reply
cache budget was 1 GB. The driver used seed `20261012`, cycling 8/40/160 words
before adding the input identifier.

| Proxy input | SHA-256 |
|---|---|
| `models/minilm/model.onnx` | `759c3cd2b7fe7e93933ad23c4c9181b7396442a2ed746ec7c1d46192c469c46e` |
| `models/minilm/tokenizer.json` | `da0e79933b9ed51798a3ae27893d3c5fa4a201126cef75586296df9b4d2c62a0` |
| `models/bge/model.onnx` | `828e1496d7fabb79cfa4dcd84fa38625c0d3d21da474a00f08db0f559940cf35` |
| `models/bge/tokenizer.json` | `d241a60d5e8f04cc1b2b3e9ef7a4921b27bf526d9f6050ab90f9267a1f9e5c66` |

For same-build A/A, run the same build once per arm in separate output directories:

```bash
EMB_BENCH_OUT="$PWD/bench-out/inference/aa-1a" just bench-inference \
  10 2 both 1,4,8,16 '^BenchmarkInferencePairs$/(single-minilm|paired-multi)/(warm|cold)$'
```

For each cell and metric, the largest absolute paired delta is the estimated
noise band. At 10 offers/s the fixed-rate cells describe that load only; the
two-second window is too short to establish an inference p99 improvement.

Five same-build pairs each covered 32 cells, for 9,663,658 completions, 170
separately counted drops and zero errors. At eight clients, cold twin
saturation completed 9–25 commands per run, with median 8.01 commands/s and a
paired A/A band of 7.78 commands/s. Median in-process CPU was 919 ms/completion
with a 649 ms band. As a control, warm twin saturation at eight clients had a
55,910 commands/s median with a 4,650 commands/s band. These are noise and
workload diagnostics, not portable capacity figures.

Separate cold twin saturation profiles at eight clients:

- CPU: 48.77/52.60 sampled CPU seconds were native ONNX Runtime frames;
  another 3.51 seconds were on the Go-to-ORT `Run` stack. Samples covered 52.60
  of 74.57 measured process CPU seconds. Unsampled CPU was not assigned to
  ORT. Other sampled stacks totaled 0.32 seconds, including the driver.
- After drain, `MONITOR` covered all 32 legs of 16 commands. MiniLM/BGE ran
  5/4 batches, had zero cache hits, and ended at 0.659/0.588 padding efficiency.
  `EMB.STATS` agreed on 32 requests and counted no admission refusals or
  throttling. Per-leg unattributed wall time was 7.8%/23.9%; neither summing
  overlapping legs nor treating `run_us` as pure native time measures client
  latency.
- Separate phase instrumentation saw 49 output shape changes in 50 runs.
  Of scoped phase time, 99.67% was inside the native invocation, 0.27% in
  tokenization, 0.05% in pooling, 0.01% in tensor setup, and <0.01% in padding.
  These are sums of overlapping phase durations, not CPU or latency shares
  of the whole request. Native compute and spinning were not separated.
- Output tensor construction was 85.7% of sampled Go allocation bytes.
  Tensor inputs, pooling and padding each accounted for about 1–1.5%;
  cache-key construction accounted for 0.85%. The allocation capture includes
  profiler overhead and does not measure native allocations.

```bash
go test ./internal/onnx -run='^$' \
  -bench='^BenchmarkRuntimeSessionRun$/^mixed-shapes$' -benchtime=32x -benchmem
```

On unchanged production code, alternating the common shapes allocated
693,109 B/run and 26 allocs/run. The same shapes in isolation used 184–185
B/run and 10 allocs/run. Before testing output storage reuse, the primary
end-to-end metric was set to CPU per cold twin completion at eight saturated
clients. Guards: fixed-rate cold twins at four clients, saturated warm twins
at eight, and single-model cold saturation at eight. Throughput, tail
latency, drops, exact replies and memory are all guard metrics.

#### Candidate result: rejected

The isolated candidate reattached each exact output shape to session-local
storage capped at 2 MiB. Alternating shapes fell to 12,139 B/run and 25
allocs/run; stable-shape allocations stayed at 184–185 B/run. Reprofiling
confirmed that the allocation fell at tensor construction rather than
reappearing in another Go allocation phase. Native invocation still
dominated. Alternating shapes (including explicit mask zeros) produced
identical float bits on both builds, and an injected construction failure
left the next run able to recreate the tensor. Targeted ONNX, pipeline and
server race tests passed.

Five interleaved pairs used the same corrected driver and unchanged settings.
Cold twins at eight saturated clients completed 109 → 125 commands in total
with zero drops and errors. A is unchanged; B is the candidate. Ranges are
across the five samples per arm. Paired deltas are B−A, not differences of arm
medians.

| Primary cell metric | A median [range] | B median [range] | Median paired delta | A/A band |
|---|---:|---:|---:|---:|
| Completions/s | 9.85 [7.27–10.07] | 9.40 [7.27–12.72] | +1.39 | 7.78 |
| Pair p50, ms | 863 [793–962] | 866 [713–1,200] | −97 | 1,495 |
| Pair p95, ms | 948 [885–1,370] | 1,094 [744–1,608] | −141 | 1,473 |
| Pair p99, ms | 1,109 [926–1,370] | 1,094 [752–1,608] | −276 | 1,421 |
| Process CPU/completion, ms | 851 [836–970] | 827 [672–963] | −37 | 649 |
| Process CPU/inferred row, ms | 425 [418–485] | 413 [336–482] | −19 | 324 |
| Go KiB allocated/completion | 355 [354–370] | 68 [56–126] | −287 | 45 |
| Go allocations/completion | 54 [32–87] | 7 [7–9] | −47 | 48 |
| End RSS, MiB | 671 [650–708] | 663 [644–680] | +2.3 | 38.8 |

The primary CPU deltas were −107, −178, −24, +128 and −37 ms/completion:
four of five improved, but the median benefit did not clear the noise band.
The byte-allocation benefit did clear its band in the primary cell; it did not
establish an end-to-end improvement. No guard showed a repeatable throughput,
tail or RSS regression beyond its A/A band. Guard completions were 817 → 775
(single cold saturation), 585,495 → 600,472 (warm twin saturation) and 84 → 93
(fixed cold twin at 100 offers per arm, with 16 → 7 drops). All three had zero
errors. The short windows and unqualified host preclude a p99 or production
capacity claim.

No runtime change was retained. The combined tooling was rechecked against
the same unchanged runtime, with valid results in all four primary/guard
cells. The plain-EMB gate passed 12/12 assertions, and the two-model verifier
passed 5/5 byte comparisons. Qualified-host gates were not run, and the proxy
models do not validate the production SigLIP2/export pair.


### Measured effect of the budget and the tuner

Apple M4 (10 cores), two models (`minilm` fp32, `bge` fp32, both 384-dim),
unique texts so every request is a cache miss, one run per cell. `legacy` is the
same binary with `cpu_budget: off`, which is the pre-change sizing policy: every
model derives its own pool from the machine's core count.

| workload (steady request rate) | legacy | calibrated | change |
|---|---|---|---|
| 2 models, unbatched worker pools, c=4 each | 29.5 + 16.0 = 45.5 req/s, p99 531/1222 ms | 164 + 75 = 239 req/s, p99 51/148 ms | **5.3×** throughput, ~9× p99 |
| 2 models, batching on (default), c=4 each | 20.8 + 15.9 = 36.7 req/s, p99 436/1012 ms | 100 + 45 = 145 req/s, p99 54/157 ms | **4.0×** throughput, ~8× p99 |
| 1 model, unbatched pool, c=8 | 50.7 req/s, p99 545 ms | 238 req/s, p99 80 ms | **4.7×** throughput, ~7× p99 |
| 1 model, batching on (default), c=8 | 152 req/s, p99 58 ms | 154 req/s, p99 59 ms | parity — the tuner selects the same width legacy derived |

Selected layouts: batched models settle on one session at width 8 (`minilm`) and
4 (`bge`) when they own the whole budget, and 4 each when two models share it;
unbatched models settle on 4 sessions × 1 thread each. Every layout was stable
across three consecutive start-ups; the paired cases were also measured against
explicit widths to confirm the chosen pair is the best available (e.g. forcing
`minilm` to 8 threads alongside `bge` drops the pair from ~145 to ~51 req/s).
Two correctness-relevant details the measurements forced: the trial must serve a
representative **batch** (scoring single rows picked 2 threads for `bge`, where
4 serves 2.5× the requests), and within run-to-run noise the **wider** width
must win for a batching pool, because the trial's batch is smaller than the
coalesced one the pool serves.

Reproduce with an explicit-width config (see the `intra_op_threads` rows in
[docs/configuration.md](docs/configuration.md#thread-budget)) or with the seeded
harness above.

## Fargate (linux/arm64, Graviton)

The sections above are measured on Apple M1 Pro (macOS). The deployment target is
Fargate CPU tasks on **ARM** (`linux/arm64`, Graviton), where the ISA (NEON), the
scheduler, and ONNX Runtime's MLAS kernels differ from both macOS and x86. The
Fargate benchmark harness (`bench/fargate/`) is the methodology used to validate
every performance proposal in this roadmap:

1. **Build** the server image for `--platform linux/arm64` (Docker; the Dockerfile already maps `TARGETARCH=arm64` → ORT `aarch64` + libtokenizers `linux-aarch64`).
2. **Run** the server in a container bounded by `docker run --cpus N --memory M` at the Fargate vCPU tiers (1/2/4/8) — Docker's cpuset quota models the Fargate CPU quota.
3. **Drive** fixed-length and prewarmed cache-hit controls with `redis-benchmark`. The Ruby RESP driver (`bench/fargate/load.rb`) drives cache-disabled `unique-text` at each requested pipeline depth and the unchanged mixed-length corpus at depth 1. Cells run at each tier and client count inside `nix develop`.
4. **Emit** a versioned baseline (`bench/fargate/baseline.<sha>.json`) with per-cell req/s, p50/p90/p99, and **padding efficiency** (real tokens / processed token-slots, computed with the real tokenizer over a `max_batch` window).
5. **Diff** any two results with `just bench-fargate-diff <a> <b>` for per-cell PASS/FAIL.

```bash
nix develop
just bench-fargate-baseline          # run 1 + run 2 → noise gate (req/s ±5%, p50 ±10% median-of-3)
just bench-fargate-diff <sha1> <sha2>
```

**Gold reference** is an ARM64 Linux host (real Graviton, or an ARM64 CI runner).
Apple Silicon can run the `linux/arm64` image without CPU emulation, but
Darwin-host results are exploratory. The harness tags them `host.gold: false`;
they cannot become baselines.

All harness tooling (Go build, redis-benchmark, redis-cli, ruby) runs inside
`nix develop`; Docker is the only host-level dependency (used solely to emulate
the Fargate CPU/memory quota).

## CUDA GPU (Modal T4)

This is a first-look GPU comparison, not a qualified performance-reference run:
the host is a shared Modal container, so absolute numbers are not comparable
across hosts or runs. Measured **2026-12-17** on Modal `T4`:

- GPU: NVIDIA Tesla T4, compute capability `7.5` (`sm_75`), 15,360 MiB VRAM,
  driver `620.70.10`
- Container: Linux gVisor x86_64, 17 vCPU; ONNX Runtime 1.27.1 GPU package on
  CUDA 13.0.2 / cuDNN 9; `emb` built by `Dockerfile.cuda`
- Model: `Xenova/all-MiniLM-L6-v2` (`model.onnx`, dim 384, fp32, `pooling:
  mean`, `normalize: true`, `max_length: 128`), reply cache disabled
- Method: `just bench-gpu-sweep T4 3 500` — three interleaved rounds, 500
  requests per arm, median per arm. Sequential = one `EMB minilm "hello world"`
  `BLOB` call per request; batch-8 = one `EMB` with eight texts; concurrent-4 /
  concurrent-16 = four/sixteen independent RESP clients issuing sequential
  `EMB` calls. CUDA and CPU use the same container and model files.

Defaults validated by the sweep: CUDA resolves `execution_provider_resolved:
cuda`, `execution_provider_reason: cuda available on device 0 (arch sm_75)`,
`batch_determinism: passed`, tolerance `1e-4`, max solo-vs-batch drift `0.0`.
The `auto` provider resolves to the same CUDA provider and architecture on the
T4 without an explicit provider override.

### CUDA vs CPU (defaults)

| Workload | CPU baseline (17 vCPU) | CUDA (T4) | CUDA / CPU |
|---|---:|---:|---:|
| Sequential p50 / p99 | `4.01 / 4.71 ms` | `1.33 / 1.86 ms` | ~3.0× / 2.5× |
| Sequential throughput | `248 req/s` | `698 req/s` | **2.8×** |
| Batch-8 p50 / throughput | `8.96 ms / 909 texts/s` | `1.68 ms / 4,729 texts/s` | **5.2×** |
| Concurrent-4 p50 / throughput | `8.68 ms / 442 req/s` | `2.06 ms / 1,848 req/s` | **4.2×** |
| Concurrent-16 p50 / throughput | `16.74 ms / 936 req/s` | `2.25 ms / 6,235 req/s` | **6.7×** |

The CPU baseline is the server's default `cpu_budget: auto` layout (one session,
15 intra-op threads) in the same Modal container. Batching is on by default on
both providers (`timeout: 1`, `max_batch: 32`, `max_batch_tokens: 16384`); with
CUDA batching off (`batching.timeout: 0`), batch-8 throughput falls from ~4,729
to ~849 texts/s and concurrent-16 from ~6,235 to ~887 req/s, so the default
1 ms batching window is the important CUDA setting.

### CUDA configuration sweep (T4, 3 interleaved rounds × 500 requests)

| Arm | Sequential p50 | Sequential req/s | Batch-8 p50 | Batch-8 texts/s | Concurrent-4 req/s | Concurrent-16 req/s |
|---|---:|---:|---:|---:|---:|---:|
| `cpu-default` | 4.01 ms | 248 | 8.96 ms | 909 | 442 | 936 |
| `cuda-auto` | 1.43 ms | 647 | 1.77 ms | 4,475 | 1,652 | 5,339 |
| `cuda-default` | 1.33 ms | 698 | 1.68 ms | 4,729 | 1,848 | 6,235 |
| `cuda-intra1` | 1.47 ms | 644 | 1.76 ms | 4,426 | 1,737 | 5,776 |
| `cuda-intra4` | 1.46 ms | 658 | 1.79 ms | 4,256 | 1,595 | 5,778 |
| `cuda-intra8` | 1.46 ms | 644 | 1.75 ms | 4,423 | 1,747 | 6,013 |
| `cuda-tokenize8` | 1.38 ms | 667 | 1.78 ms | 4,418 | 1,688 | 5,684 |
| `cuda-intra8-tokenize8` | 1.38 ms | 660 | 1.73 ms | 4,413 | 1,738 | 5,683 |
| `cuda-intra8-tokenize8-spin-off` | 1.48 ms | 638 | 1.76 ms | 4,409 | 1,608 | 5,581 |
| `cuda-batch-off` | 1.48 ms | 657 | 9.45 ms | 849 | 886 | 887 |

Changing `intra_op_threads`, `tokenize_workers`, or `allow_spinning` moved
single-request numbers within the shared-host noise band and did not improve
all workloads together; the default CUDA layout (one session, `intra_op_threads`
defaulting to cores−2, `tokenize_workers` defaulting to `min(4, cores)`,
batching on, ORT default spinning) is retained. Explicit overrides remain
available for tuning a dedicated host.

Reproduce (requires Modal CLI, authenticated workspace, and a payment method
for GPU functions; `just bench-gpu-sweep` uses T4 by default):

```bash
just bench-gpu-modal T4           # smoke + CUDA-vs-CPU summary
just bench-gpu-sweep T4 3 500      # configuration sweep (GPU parameter, rounds, requests)
```

The Modal path runs the real `Dockerfile.cuda` image directly on the GPU; it
does not exercise Docker's NVIDIA container runtime or the AWS deployment
wrapper. Use `scripts/gpu-smoke.sh` on a GPU host for that boundary.

### CUDA launch and precision controls

Compared with `23b605f5d8` (CPU-style padding splits on all devices), on the
same GPU within each comparison. MiniLM FP32, 128-token cap, cache off,
eight RESP clients, one outstanding command each. Each pass shuffled 128
commands with a fixed seed. Widths were 12/44/128, 13/45/127 (odd), or 44
(uniform). With three texts per command the shuffle preceded grouping.
The CPU and GPU sweeps above are historical, not the baseline for these deltas.

First, isolate each change. Medians of six measured passes per cell in
forward/reverse stage order after warmup, **commands/s**. Launch policy
keeps CUDA windows together during collection and allows at most one
beneficial width split. The precision stage also disables TF32; the final
stage adds the expanded startup check. The no-split control uses full FP32.

| Device / workload | Baseline | Launch policy | + FP32 | + wider probe | FP32, no split |
|---|---:|---:|---:|---:|---:|
| T4 mixed, three | 401 | 387 | 372 | 378 | 289 |
| T4 mixed, one | 782 | 874 | 928 | 927 | 853 |
| T4 uniform, three | 798 | 859 | 827 | 801 | 803 |
| T4 odd, three | 368 | 435 | 425 | 420 | 299 |
| L4 mixed, three | 638 | 876 | 690 | 665 | 560 |
| L4 mixed, one | 906 | 1,610 | 1,321 | 1,342 | 1,394 |
| L4 uniform, three | 1,535 | 1,518 | 1,164 | 1,177 | 1,181 |
| L4 odd, three | 462 | 885 | 712 | 690 | 558 |

Then repeat baseline/final in ABBA order with nine measured passes per
block. Medians over 18 passes per revision, not a pooled latency percentile:

| Device / workload | Commands/s before → after | p95 ms before → after | Runs/pass before → after |
|---|---:|---:|---:|
| T4 mixed, three | 452 → 483 | 27.15 → 20.03 | 90 → 48 |
| T4 mixed, one | 939 → 901 | 11.94 → 10.36 | 80.5 → 32 |
| T4 uniform, three | 864 → 846 | 10.18 → 10.62 | 32 → 32 |
| T4 odd, three | 416 → 499 | 27.59 → 19.03 | 138 → 48 |
| L4 mixed, three | 663 → 691 | 18.41 → 13.94 | 92.5 → 48.5 |
| L4 mixed, one | 916 → 1,372 | 12.08 → 7.28 | 79 → 32 |
| L4 uniform, three | 1,548 → 1,196 | 6.73 → 7.76 | 32 → 32 |
| L4 odd, three | 482 → 707 | 24.54 → 13.15 | 137.5 → 48 |

T4 mixed throughput changed direction between runs; do not infer a general
speedup. On L4, uniform work lost 23% throughput even with unchanged launch
counts. The staged comparison isolates the cost of giving up TF32. This is
a precision tradeoff, not throughput parity with the former TF32 build.

Compare each result with **solo inference at the same precision**. In the
extended run the L4 baseline exceeded `1e-4` in 234/23,040 vectors. Final
T4 and L4 had zero violations each (worst absolute error `2.04e-7` or
less). L4 solo outputs themselves changed by up to `2.14e-4` between
precision modes. On L4 a control build retaining TF32 and using the wider
probe reported `failed` and served single rows with zero effective batch
timeout. Both production images passed `just bench-gpu-modal` and both
guarded Go CUDA integration tests ran without skipping.

A separate probe timer used five paired trials after warmup. Median time
from session creation **completion** through probe cleanup rose from
23.8 to 124.6 ms on T4 and 18.7 to 44.6 ms on L4, once per model load.

On the Apple M5 Pro CPU, five alternating comparisons with a repeated
baseline used 96 texts per pass. Final median paired throughput changes
were +8.6% for three-text MiniLM commands, +0.3% for single-text MiniLM
and −0.7% for short MiniLM/BGE pairs, all inside the respective same-build
noise bands. Both models matched solo bytes in the 1,536-vector width sweep.

### FP32 MiniLM on L4 and T4

Same workload and CUDA runtime as the launch study, against `0a62902991`,
with TF32 **off throughout**. This study compared tensor storage reuse
alone with a separately exported graph that also fused attention and returned
masked means. For 12 rows of 44 tokens the L4 execution trace went from
183 operators to 54, and output from 811,008 to 18,432 bytes.

Median **commands/s (p95 ms)** over 18 measured passes per cell, nine in
each direction after warmup. Each three-way comparison ran in one Modal
container. Shared hosts, not cross-device or cross-run comparisons.

| Device / workload | Prior FP32 | Buffer reuse | Reuse + export |
|---|---:|---:|---:|
| L4 uniform, three | 1,137 (12.80) | 1,414 (7.01) | 1,881 (5.14) |
| L4 mixed, three | 681 (16.15) | 813 (11.22) | 1,029 (8.93) |
| L4 odd, three | 696 (12.92) | 821 (10.84) | 1,002 (9.17) |
| L4 mixed, one | 1,326 (7.39) | 1,638 (5.76) | 2,115 (4.56) |
| T4 uniform, three | 849 (10.41) | 913 (9.64) | 1,036 (8.75) |
| T4 mixed, three | 501 (18.96) | 523 (18.25) | 572 (17.08) |
| T4 odd, three | 491 (18.48) | 512 (18.17) | 563 (17.60) |
| T4 mixed, one | 896 (10.34) | 964 (9.57) | 1,164 (8.15) |

Including short and long controls (12 and 128 tokens), each arm returned
36,864 timed vectors per device. None exceeded `1e-4` against either
its own solo vectors or prior FP32 solo vectors (maximum `2.31e-7`).
All 1,669 buffer-reuse solo results per device matched prior bytes. The export
changed all 1,669. At zero tolerance both graphs disabled batching on both
GPUs and the checked replies matched their respective solo bytes.

In a separate ten-pass experiment with the fused, pooled graph, CUDA Graph
replay versus the same device I/O binding without capture improved uniform
throughput by 8.4% on L4 and 1.3% on T4. Mixed three-text gains were 2.3%
and 0.1%. The server does not retain a per-shape device graph cache.

On the M5 Pro, five paired 384-text MiniLM replays reduced allocated bytes
by 91% for both single- and three-text commands. Throughput changes were
within same-build variation. MiniLM and BGE matched prior solo bytes in the
1,536-vector CPU width sweep.

The fused export above was a model preparation experiment, not a runtime
optimization. emb does not identify or rewrite individual models. Use the
buffer-reuse column for the stock graph, not the separate export's results.

## Reproduce

```bash
# Single-threaded (1 worker, 1 client, 500 requests)
just bench-redis-single

# Multi-threaded (10 workers, 16 clients, 2000 requests)
just bench-redis-multi

# Both
just bench-redis

# Cache hit benchmark (1 client, same text, 500 requests)
just bench-cache

# Cache hit benchmark with explicit size
just bench-cache-size size="64MB"

# Client-side (Ruby) harness under the CPU partition (default 6 app / 4 bench CPUs)
just bench-ruby

# Client-side harness with a different partition on a 10-CPU box
just bench-ruby app_cpus=6 bench_cpus=4 config="bench-cpu-partition.yaml"

# All benchmarks
just bench-all
```

## Notes

- Unlike SET/GET (~1µs), each EMB runs an ONNX inference (~5ms). High pipelining (`-P 512`) queues hundreds of inferences behind a single worker and produces misleading throughput numbers.
- Multi-worker throughput peaks at 10 workers (M4 has 10 cores). Adding more clients beyond 16 increases queueing with diminishing returns.
- The model is loaded lazily on first request. The first request includes ~800ms model-loading overhead.
- **Cache hit** throughput is bounded by RESP serialization and network I/O, not ONNX. Expect 2–4 orders of magnitude improvement over inference.
- The cache uses an LRU eviction policy. If the working set exceeds `cache_max_bytes`, evictions begin. Monitor `cache_evictions` and `cache_hit_rate` via `EMB.INFO` to tune the cache size.
- `-cache auto` sizes to ~13% of system RAM (20% of the memory left after a 10% safety margin and a 25% model reserve), floored at 64 MB and capped at 50% of total RAM — **no fixed byte ceiling** (the old 500 MB cap was removed; see the working-set section above).
