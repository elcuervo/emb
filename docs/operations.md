# Operations

## Health checks

`EMB.READY` returns `+OK` when the server is ready to serve traffic, or `-ERR`
with a reason (`loading`, `draining`, `no models`). Point your load balancer's
TCP health check at it, or use the client's `ready?`/`ready` helpers:

```bash
redis-cli EMB.READY
# → OK
```

```ruby
Emb.ready?  # => true
Emb.ready   # => "ready"
```

`EMB.READY` is the process state: "ready" once every model configured for
preload has decided layout. It is not a per-model warranty — a model left lazy
is laid out on first use, and `EMB.MODELS` reports each model's own answer:

| Status | Meaning |
|---|---|
| `ready` | the embedding layout is decided; requests are served |
| `loading` | the layout is being decided now, off the request path |
| `uninitialized` | lazy and not yet asked for anything (never preloaded) |
| `failed` | initialization failed; the reason is in the server log |

A request for a model whose layout is undecided is answered
`ERR not ready: model "x" is initializing` instead of waiting for calibration, so
a cold model cannot park the request path — the first requests after a cold boot
of a lazy model are refusals, and they succeed once `EMB.MODELS` reports
`ready`. Configure `preload: true` for a model on a serving path if you would
rather pay that cost at boot.

## Concurrent text cache misses

With the reply cache enabled, `EMB`, `EMB.MULTI` and scripted `emb.embed`
can wait for the same cold text on the same loaded model. A command with
multiple missing texts participates only if the model passed the batch
determinism probe. The server tracks up to 4,096 outstanding keys. At
capacity, new keys use ordinary inference admission; callers for existing
keys can still wait. Disabling the reply cache disables sharing.

Each caller keeps its admission deadline. A waiter timing out does not stop
the run: plain `EMB` reports busy and `EMB.MULTI` returns null for that leg.
A shared response is neither a cache hit nor another inference run. Cache
miss probes therefore do not measure the number of rows sent to the model.

A global or model-scoped flush removes stored results, not work in flight.
A run finishing after the flush can populate the cache again. If a result
is evicted, flushed or too large to retain, callers already waiting can
still receive it. Those callers never put it back into the cache.

## Connection lifecycle

Three knobs bound the server's connection and request surface. `idle_timeout`
defaults to **15 minutes** (set `0` to disable reaping entirely); the two caps
default to `0` (unlimited).

```yaml
idle_timeout: 15m
max_connections: 100
max_concurrent_requests: 32
```

Equivalent flags: `-idle-timeout 15m`, `-max-connections 100`,
`-max-concurrent-requests 32`.

- `idle_timeout` reaps connections that stop sending commands, bounding file
  descriptors and zombie-diagnosis noise. Pooled Redis clients reconnect
  transparently; a long-idle interactive session is closed and must reconnect.
- `max_connections` refuses connections at the cap; refused sockets are closed
  immediately without being counted.
- `max_concurrent_requests` answers `EMB`/`EMB.MULTI` with `ERR busy ...` while
  at the cap, giving consumers backpressure instead of unbounded queueing.
  Control commands (`PING`, `AUTH`, `EMB.READY`, `EMB.STATS`, `EMB.MODELS`,
  `EMB.INFO`, `EMB.HELP`) always answer so ops can still probe a saturated
  server.

### Shutdown

SIGTERM, SIGINT, and the `SHUTDOWN` command run one sequence (see
[SHUTDOWN](commands.md#shutdown) for the command's flags and replies):

1. **Grace** — when the shutdown is not `NOW` and `shutdown_timeout` is above
   zero, the server waits up to that many seconds while clients other than
   blocked `SHUTDOWN` callers are still connected. During the grace it keeps
   accepting connections and serves every command, and `EMB.READY` replies
   `draining` so probes move traffic away. The wait ends at the deadline or
   within 100ms of the last such client leaving. `INFO server` reports
   `shutdown_in_milliseconds` for the remaining time. The default
   `shutdown_timeout` is **0**: like a standalone Redis (which waits only for
   lagging replicas), emb then stops clients immediately. Set it when a load
   balancer needs time to deregister the instance.
2. **Clients stop** — the listening socket closes, so new connections are
   refused (the `ECONNREFUSED` a Redis client retries on). Idle connections are
   closed; a running command finishes and its connection closes right after the
   reply; anything not yet executing gets no reply and its connection closes. No
   shutdown-specific RESP error is ever sent — the removed `ERR server shutting
   down` was the breaking change of this release.
3. **Drain, snapshot, telemetry** — in-flight inference gets its full
   `shutdown_timeout`-independent budget of 30 seconds, then the final snapshot
   is attempted within that same budget, telemetry flushes, and ONNX Runtime
   resources are released. The process exits 0.

Each snapshot captures shards independently and records the cache generation
before walking them; a concurrent write can be absent from that capture but
keeps the cache dirty. Shutdown waits for an in-flight periodic save, then
rechecks dirtiness and writes only the needed final snapshot within the
remaining context. A clean overlapping save is not repeated.

Signals run the sequence with the flags in `shutdown_on_sigterm` /
`shutdown_on_sigint` (`default`, `save`, `nosave`, `now`, `force`). A second
SIGINT while a shutdown is pending logs `You insist... exiting now.` and exits
immediately with status **1**, without draining or snapshotting (as in Redis);
deploy `SHUTDOWN ABORT` to cancel a pending shutdown instead, which returns the
server to normal operation. A repeated SIGTERM is ignored: it changes nothing.
A signal received while models load or the snapshot restores stops startup at
the next step boundary and exits **0** without writing a snapshot.

`CONFIG SET shutdown_timeout` and the two signal parameters apply to the next
shutdown. Both spellings work in `CONFIG`: the canonical `shutdown_timeout` and
Redis's `shutdown-timeout`, for every parameter.

**Stop-timeout budget.** An orchestrator's kill timeout must cover
`shutdown_timeout` + up to 30s of drain + the final snapshot. ECS on Fargate caps
a stop timeout at 120s, so `shutdown_timeout` must stay well under 90s there.

**Deliberate differences from Redis:** emb sends no `-LOADING` (it listens only
once ready, so TCP health checks stay correct); it does not pause writes during
the grace (it has no replicas, and the snapshot is taken after the drain); a
snapshot failure never keeps the process running (the cache is rebuildable, as
if `FORCE` were set); and with no password, `SHUTDOWN` is loopback-only.

## Release verification

Every tag publishes three tarballs and a `SHA256SUMS` manifest. The release
workflow builds each tarball, executes its `emb -version`, and asserts the
output matches the tag; it then starts the published amd64 server against the
minilm fixture and requires `INFO` to report `emb_version:<tag>`.

Verify a downloaded artifact by hand:

```bash
gh release download v0.5.0.pre1 --pattern 'emb_*_linux_amd64.tar.gz' --pattern SHA256SUMS
sha256sum -c SHA256SUMS
tar xzf emb_0.5.0.pre1_linux_amd64.tar.gz -C /tmp/emb-check
/tmp/emb-check/emb -version            # prints 0.5.0.pre1
```

Replace `0.5.0.pre1` with the tag being verified; the asset name is the tag
without its leading `v`.

`install.sh` verifies the manifest before extraction and refuses a release
without one; `EMB_SKIP_VERIFY=1` installs without the check.

### Docker release images and architectures

Every tag also builds and pushes the server images to Docker Hub. Stable
releases (`vX.Y.Z`) publish `elcuervo/emb:<version>`, `elcuervo/emb:latest`,
`elcuervo/emb:cuda-<version>`, and `elcuervo/emb:cuda-latest`; prereleases
(`vX.Y.Z.preN`) publish only their versioned tags. The CPU image supports
`linux/amd64,linux/arm64`; the CUDA image is `linux/amd64` only because the
official ONNX Runtime GPU Linux NuGet package ships only `linux-x64`. Peer
image-platform comparison (TEI, Infinity, vLLM): see
[AWS GPU deployment](aws-gpu-deployment.md#architecture-comparison-with-peer-embedding-servers).

The workflow verifies every pushed image tag with
`scripts/check-image-platforms.sh` before a release succeeds, and verifies the
CUDA image reports the release version. Re-check a published tag by hand with:

```bash
scripts/check-image-platforms.sh elcuervo/emb:0.5.0 linux/amd64,linux/arm64
scripts/check-image-platforms.sh elcuervo/emb:cuda-0.5.0 linux/amd64
```

Image publishing uses the repository `DOCKER_PASSWORD` secret and
`DOCKER_USER` variable (default `elcuervo`). To test the image build/push path
without creating a release, run the Release workflow manually with
`publish_images: true` and `image_tag: ci`; this pushes only
`elcuervo/emb:ci` and `elcuervo/emb:cuda-ci` and never moves `latest` or
`cuda-latest`. For local builds and private registries see
[AWS GPU deployment](aws-gpu-deployment.md#build-and-push-the-cuda-image).

### Verifying a deployment

The sandbox bridge and the DNS service are deployed by hand, so a release can
be live while one of them still runs the previous revision. `just deploy-check`
probes the bridge's `/api/status` (server version and preset SHA1s) and the DNS
`/version`, and compares both with this repository. The expected preset set is
the sandbox config's own `scripts:` list, so a preset the sandbox does not
preload is not reported missing.

Exit 1 means **stale** — the endpoint is the service, and a version or preset
digest differs; run `just sandbox-deploy` / `just dns-deploy` again. Exit 2
means **not the service** — unreachable, or a reply that is not the status JSON
or a version string (a proxy error page, a wrong host); that may be the network
rather than the deployment, and redeploying does not fix it. A status probe
that reported `busy` is retried once before the run is decided.
The public `/api/exec` bridge consumes a per-client/global rate token before it
reads or decodes the request body, so malformed submissions are charged and
capacity refusals return immediately as HTTP 429. The default command slot is
one because the upstream RESP connection is serialized; `/api/status` remains a
nonblocking probe. A command whose write, flush, or non-timeout reply-read
transport error leaves execution uncertain is reported unavailable rather than
replayed, because the server may already have executed it. A reply deadline
remains a timeout (HTTP 504). Bridge changes are deployed manually with
`just sandbox-deploy`; static-site
CI does not update `website/repl`.
`just website-presets-live-check` runs the preset half alone.

## Troubleshooting

### Missing ONNX Runtime

Startup probes the executable's directory first, then the loader path. If none
resolve, the error names every path it tried, in order:

```text
initializing ONNX Runtime: loading ONNX Runtime: tried /usr/local/bin/onnxruntime.so,
…, onnxruntime.so, libonnxruntime.so, libonnxruntime.so.1;
pass -ort-lib <dir> or install it beside the binary: …
```

Pass the directory containing `libonnxruntime.so` (or the library file itself):

```bash
emb -ort-lib /opt/onnxruntime/lib -config /etc/emb/config.yaml
```

`-ort-lib` overrides the co-located copy and the loader path. On Linux,
`LD_LIBRARY_PATH=/opt/onnxruntime/lib` works too. The release tarballs place the
library beside the binary, so neither is needed there.

## Observability

`EMB.STATS` reports uptime, total requests, live `connections` and
`active_requests` (the real in-flight count), a per-model breakdown
(requests, avg latency, tokens, errors, pooling), live process resources
(`mem` = RSS MB, `cpu_user_usec`/`cpu_sys_usec`, `goroutines`), the cache
counters, and the effective
`idle_timeout_ms`/`max_connections`/`max_concurrent_requests` — a 10-second
check to classify a CPU/stuck-traffic incident as volume, saturation, or
churn (and to confirm no memory leak: RSS/goroutines flat between polls).

### Dispatch and run counters

`EMB.INFO <model>` and the per-model lines of `EMB.STATS` report, separately for
the script path (`script_*`), the embedding path (`embed_*`) and the image path
(`image_*`):

- `dispatch_wait_us` — cumulative time requests spent waiting for a free
  session or worker (image path: `image_dispatch_wait_us`)
- `run_us` — cumulative ORT inference time (`image_run_us`)
- `preprocess_us` — image path only: cumulative tensor preprocessing before
  inference (`image_preprocess_us`)
- `runs` — inference runs (`image_runs`)
- `sessions_busy` / `sessions_total` — live session occupancy (image path:
  `image_sessions_busy` / `image_sessions`)

All are cumulative except the gauges, and reads are atomic. Derive an average
from two reads: `(wait_us₂ − wait_us₁) / (runs₂ − runs₁)` is the mean dispatch
wait per run, and the same for `run_us`. A serial workload keeps the mean wait
near zero; when concurrency exceeds `sessions_total`, the wait grows and
`sessions_busy` sits at `sessions_total`. A rising `run_us` at flat load points
points at CPU contention (see the thread budget in
[configuration](./configuration.md#thread-budget)). Image phase totals share the
request's `MONITOR` attribution rather than subtracting from whole-request
latency, and reading them never opens an image session: a model whose image
plan has not materialized reports zeroed totals and `0/0` sessions instead of
being initialized by the read.

`EMB.STATS` also carries `per_model_images`, the `" | "`-joined image totals for
models with image traffic or an opened image pool, one segment per model:
`name: preprocess=<n>us dispatch=<n>us admit=<n>us run=<n>us runs=<n> busy=<busy>/<total>`.
Models without image traffic or an opened image pool have no segment.

`MONITOR [seq] [limit]` exposes the last completed-request events (up to 8192,
oldest evicted) for per-request visibility: latency percentiles, error and
volume attribution per model, and each request's own path and phases. It is named
after Redis's `MONITOR` but is a bounded sequence-query rather than a long-lived
stream — pass the last `seq` you saw to fetch only newer events, which is how
[`emb-top`](#monitoring-emb-top) keeps its cost near zero. Request texts are
never included.

Every event carries `cached_texts` (how many of its items the reply cache
answered — texts, or for `EMB.IMG`/`EMB.IMGMULTI` the cache-served images: a
fully cached image counts once; a partially cached image counts zero until one
request serves all of its outputs from the cache) and, when the server measured
them, `dispatch_us`, `admit_us`, `run_us` and `preprocess_us`: the time that
request's *uncached* work spent waiting for a session or batch window, waiting
at the process CPU gate, running, and — for an image request — preprocessing its
tensors. Image work is attributed the same way through the same fields: a
request that runs inference reports the phases it paid, a fully cache-served
image request reports its cached items with no measured phase work and still
reads `attributed 1` (the server measured that
nothing ran), and a partial cache hit reports only the phases its misses
incurred. `attributed` says whether those phases were measured at all — a
request the server could not measure (for example one that failed before
touching the image pipeline) reports `attributed 0` with zero phases, which is
absent attribution, not a free run. The phases never sum to more than the
request's `latency_us`: whatever the latency includes beyond them (protocol,
tokenization, the cache lookup, encoding) stays unattributed rather than being
assigned to a phase. On a server that predates these fields the event is the
original six fields, which a reader must treat as "not measured" rather than as
zero.

When concurrent text requests share an in-flight cache miss, only the owner
reports the inference phases. A request served entirely by joining other
requests still counts toward volume and latency, but reports `attributed 0`:
it neither ran inference nor hit the reply cache. `MONITOR` does not distinguish
these joins from other unmeasured work. Treat attributed sample counts in
`emb-top` as a subset of completions, not a count of all requests.

`INFO [section...]` renders Redis-format sections; with no argument it returns
all of them:

- **# Server** — `redis_version`, `emb_version`, `uptime_secs`, `process_id`
- **# Cache** — hits, misses, hit rate, evictions, entries, byte usage
- **# Keyspace** — per-model `db0:model=…,keys=…,hits=…,misses=…,hit_rate=…`
- **# Stats** — `total_requests`, `total_tokens`, `total_errors`, `models_loaded`, `total_net_input_bytes`, `total_net_output_bytes`
- **# Memory** — `used_memory_rss_bytes` (process RSS incl. ONNX/CGo), `used_memory_heap_bytes`, `goroutines`, `total_system_memory_bytes`
- **# CPU** — `used_cpu_user_usec`, `used_cpu_sys_usec`, `gomaxprocs`
- **# Clients** — `active_requests`

`CONFIG GET [glob]` reads the live configuration registry (`CONFIG GET cache*`),
and `CONFIG SET` tunes it at runtime — including **live cache resizing**
(`CONFIG SET cache 1GB` evicts immediately) and swapping the `password` (affects
new connections only). Read-only parameters (listen address, TLS, models) are
reported by `GET` but rejected by `SET`. Both require authentication, matching
Redis semantics.

### Autotune state

`EMB.INFO <model>` also reports the script path's runtime autotune state:

- `script_traffic_class` — `idle`, `latency`, `throughput`, or `saturated`
- `script_inflight` — evaluations running right now
- `script_concurrency_current` — effective per-session allowance
- `script_concurrency_target` — the configured cap it may grow to
- `script_autotune_active` — 1 when the controller is adapting, 0 when fixed
  (`capacity: latency`/`throughput` or `autotune: off`)

Reading it is how you tell queueing from compute: `latency` with `inflight`
below `script_sessions` means capacity is idle; `throughput` means requests are
sharing sessions; `saturated` means CPU is the bottleneck and the controller
refuses to grow — expect a `script inference is CPU-saturated` log line and
raise `script_workers`/`intra_op_threads` rather than concurrency. The kill
switch is `autotune: off`, which pins the allowance at the configured value.
A `saturated` class with a high `dispatch_wait_us`/`run_us` ratio is the signal
that the model is under-provisioned, not under-shared.

### OTLP metrics export

`emb` can push the same metrics over OTLP/HTTP to any collector or vendor
backend. Export is off until an endpoint is configured:

```bash
./bin/emb -config config.yaml -otel-endpoint http://localhost:4318
```

See [Configuration → Telemetry](configuration.md#telemetry-opentelemetry) for the
settings and the standard `OTEL_*` variables. Counters are sent with delta
temporality, which is what Datadog's OTLP metrics intake expects.

If a payload fails, it is discarded but the cumulative-counter and histogram
baselines are not advanced. The next successful export includes measurements
since the last successful baseline. If the endpoint accepted a payload before
the failure became visible to the exporter, recovery can overlap that payload;
delivery is not exactly once. The final shutdown export serializes behind any
in-flight export and is bounded by the shutdown context.

**Datadog.** Two deployment shapes work:

*Through the Datadog Agent (same host):*

```yaml
# datadog.yaml
otlp_config:
  receiver:
    protocols:
      http:
        endpoint: 0.0.0.0:4318
```

```bash
OTEL_EXPORTER_OTLP_ENDPOINT=http://localhost:4318 \
OTEL_SERVICE_NAME=emb \
  ./bin/emb -config config.yaml
```

*Straight to Datadog's OTLP intake (no Agent, no Collector).* Use your site's
endpoint and API key; the `resource_attributes_as_tags` option turns the
resource attributes into Datadog tags:

```bash
OTEL_EXPORTER_OTLP_METRICS_ENDPOINT=https://otlp.datadoghq.com/v1/metrics \
OTEL_EXPORTER_OTLP_METRICS_PROTOCOL=http/protobuf \
OTEL_SERVICE_NAME=emb \
./bin/emb -config config.yaml \
  -otel-header "dd-api-key=$DD_API_KEY" \
  -otel-header 'dd-otel-metric-config={"resource_attributes_as_tags": true}'
```

Useful dashboard queries: `sum:emb.requests{service:emb}.as_count()` (req/s),
`sum:emb.requests{service:emb} by {model}.as_count()` (per-model),
`sum:emb.errors{service:emb}.as_count()`, `avg:emb.active_requests{service:emb}`,
and `avg:process.memory.usage{service:emb}`.

**Client-side signals.** An application using the Ruby client emits its own
`emb.client.*` metrics and `emb.embed`/`emb.batch`/`emb.share` spans from its own
process — per-call latency including the `lazy` coalescing queue, and the observed
parallelism of a `:batch` scope. See
[the client telemetry guide](../gems/emb/TELEMETRY.md). Those numbers
measure the round trip, never the server's internal phases: use this page's
`emb.dispatch.wait`, `emb.inference.duration` and `emb.sessions.busy` for
queueing-versus-compute, and join the two on `model`.

## Monitoring: emb-sidekick

`emb-sidekick` is a standalone, read-only web monitor for an `emb` node or DNS-discovered fleet. Build it with `just build` or take `emb-sidekick` from a platform release archive; it needs neither ONNX Runtime nor Ruby. Run it where it can reach the EMB nodes (and, for a private fleet name, the VPC's DNS resolver):

```bash
# one node; open http://127.0.0.1:8080
emb-sidekick -node 127.0.0.1:6379

# explicit nodes or a name with one A/AAAA record per node
emb-sidekick -nodes 10.0.1.10:6379,10.0.1.11:6379
emb-sidekick -nodes emb.internal:6379

# upstream AUTH password is read from the environment, not a URL or browser input
EMB_SIDEKICK_PASSWORD='your-upstream-password' emb-sidekick -node emb.internal:6379 -tls

# bind on a private VPC interface only when the ingress is restricted
emb-sidekick -nodes emb.internal:6379 -listen 10.0.1.20:8080
```

`-node` is repeatable; `-nodes` accepts comma-separated targets. A bare host uses port 6379. A name expands to its address records and is re-resolved while watching; an IP literal or `localhost` stays one node. With `-tls`, certificates are verified against the configured DNS name even when a resolved IP is dialled. Use `-tls-server-name <name>` only when the certificate's name differs from the target. TLS verification is not disabled for convenience. `EMB_SIDEKICK_PASSWORD` authenticates to the upstream EMB server; it does **not** authenticate browser viewers.

At most 64 nodes can be configured or retained, including DNS-discovered nodes and responsive former fleet members. A larger configured list is rejected at startup; if DNS expands beyond the limit, the snapshot reports an error. Newly discovered peers wait while retained rows occupy the limit.

The default `-listen 127.0.0.1:8080` accepts local viewers only. For remote operators, bind explicitly to a private VPC address and restrict ingress to an operator VPN, bastion, or an authenticated reverse proxy with an ACL. **HTTP is not authentication**: anyone who can connect to the listener can read the monitor's operational data. Do not expose its plain-HTTP listener to the public internet; terminate browser TLS at the protected ingress if needed. The page and all browser assets are embedded and same-origin; runtime access requires only the configured EMB targets and, for discovery, VPC DNS. There is no CDN or external browser asset dependency.

A synthetic twelve-node demo is served at `/demo.html` on the same listener (the sandbox publishes it at https://cli.emb.is/sidekick/demo.html). Every figure on it is generated in the browser, it contacts no node and requests no live data endpoint, and it labels itself as a simulation on every screen. It exists to show the fleet (cluster) view at a scale the sandbox cannot run, not to report measurements.

Open the listener URL in a browser. A single-node target opens its node detail; a fleet opens the fleet overview. The sandbox serves an instance at https://cli.emb.is/sidekick/. The fleet overview carries the same advisory sizing sentence `emb-top` states in its `SIZING` line — the resource a node binds on, the fleet's CPU headroom and the node to inspect first — and shows none when the nodes' measured evidence supports no action. The fleet overview leads with that action: the advisory sentence, the binding resource as a tag, and a button that opens the first node named. When the evidence supports no action it says so explicitly. A cluster-health block then summarises membership as a health composition ribbon with healthy, degraded, critical and no-data counts and how many nodes report, one health summary per node with its request sparkline, p95, CPU, cache hit, error rate and sample age, and a p95-by-node chart against the fleet p95. A load distribution bar draws one segment per node, filled by health with the first node striped orange. Colours are fixed across the page: paper is healthy, amber is degraded, orange is critical or the first node's ring, and dashed grey is lost; the legend under the graph states it. Beside it, the fleet shows error rate, active requests and connections; a CPU-budget headroom meter with the minimum node, the uniform-low flag and how many nodes report a plan; saturation (admission waiters and timeouts, sessions busy and total); request-share skew with the ratio and busiest node once the fleet has settled; binding-resource counts with the first node to inspect; and unreachable/stale membership. A node graph draws one mark per member around the fleet total, with spoke width and mark size by request share and colour by health; the busiest node is highlighted and its lane pulses while motion is allowed, and the graph holds still under reduced motion. Choose a node in the graph, with a pointer or Enter/Space, or its membership row to open that node's view. Membership rows carry each node's p95, CPU, cache hit, error rate, reason and health signals, so peers compare without drilling in. In a fleet, the node view identifies itself: a `NODE n OF m` breadcrumb, a sticky node panel with an orange `NODE VIEW` header carrying the same marker and a fleet return, and the node name in the browser tab; the panel carries the node's health, request share, p95, sample age and complete signal list. A single-node target keeps the plain layout. The node view also draws a latency band for server and executed p50/p95/p99, comparison bars for share, p95, CPU and cache against the fleet, CPU-budget headroom and admission-queue figures, cache occupancy against the restore limit, and error and session histories. Select a node to inspect its model rates, latency, cache, CPU/resources, and recent completed-request events; select a model for its activity and phase evidence. The node view also shows CPU-gate waiters, timeouts and wait, peak tokens and allowance source, host throttling and steal only when nonzero, cache occupancy with restore headroom and skipped entries, counts of inputs dropped when a command exceeds the server's text, pair or image limit, with a warning when the window increased, the percentiles of requests that actually ran beside the server percentiles and the cached share, and a composition bar that splits each executed request's mean time into dispatch wait, admission wait and inference run. Headroom there means CPU-budget headroom, not a guaranteed throughput reserve, and skew means request-share skew, not utilisation. Navigation changes only the browser view, never the monitored targets. Missing measurements are shown as unavailable, not as zero, and request texts are not displayed. The live stream and `GET /api/snapshot` expose complete read-only snapshots; no browser command endpoint exists. Histories hold up to five minutes of one-second samples **in memory only**; request events are limited to five minutes or 4096 per node, the snapshot carries the most recent 128, and the browser table shows the newest 8. Response-size limits can shorten the displayed history. A sidekick restart discards all history, and older observations are not retained or exported.

![The live node view: a node context strip with health, p95, sample age and reported signals; requests, tokens, errors and in-flight; CPU, memory, connections and uptime; CPU-budget headroom and the admission queue; p50/p95/p99 server and executed percentiles on a shared latency band; and the start of the traffic charts](assets/sidekick-node-5fcd9fec.png)

## Monitoring: emb-top

`emb-top` is a live terminal dashboard for a running `emb` node. It connects
over the Redis protocol and polls `EMB.MODELS` / `EMB.INFO <model>` /
`EMB.STATS` / `MONITOR` once per second — pipelined in a single round trip —
and renders:

- aggregate **req/s** and **p95 latency** stream charts,
- a model-activity **heatmap** (rows = models, columns = recent polls, color = req/s),
- per-model req/s, tok/s, err/s, **p50/p95/p99 latency** (from `MONITOR`
  events), and identity (dim, pooling, quantization, batching),
- cache hit ratio and hit/miss/eviction rates, RSS memory, CPU % (a share of the
  node's own capacity), connections, active requests, goroutines, and a live
  event ticker,
- a latency band whose legend separates the tail every request produced from the
  tail of the requests that actually ran (`runs p95 … · n=…`), so a window that
  mixes microsecond cache answers with second-long inference says which
  population its p95 came from,
- `AUTH` / TLS support, auto-reconnect with a connection-lost banner, and a
  headless `-once` mode for scripts and CI.

<!-- topviz:begin -->
![The emb-top dashboard under load: one row per model with its request, token and latency rates beside an activity strip, request-rate and p95-latency streams, and cache, CPU and memory gauges](assets/emb-top-0bceca6b.gif)

*Captured 2026-10-16 · emb-top v0.4.3 · f08391a · 4 models · 127.0.0.1:16379.*
<!-- topviz:end -->

```bash
# watch a node
emb-top -addr localhost:6379

# watch a fleet: -node is repeatable, -nodes is comma-separated
emb-top -node emb-0.internal -node emb-1.internal -interval 1s
emb-top -nodes 127.0.0.1:16379,127.0.0.1:16380

# a name is expanded to every A/AAAA record and re-resolved while watching
emb-top -nodes emb.internal

# the port rides along: every record behind the name is dialled on 6399
emb-top -nodes emb.internal:6399

# headless: machine-readable lines (rates + latency percentiles from MONITOR)
emb-top -addr localhost:6379 -once -samples 10 -interval 1s
# t=... total_requests=6 req_rate=2.0 tok_rate=11.0 cpu_pct=14.5 lat_p50_us=1139 lat_p95_us=1801 … rec=cpu

# headless: stream the dashboard's own rendered frames (JSON lines)
emb-top -addr localhost:6379 -frames -interval 1s

# secured node
emb-top -addr localhost:6379 -password secret -tls

# TLS against a resolved address: verify the certificate against the name
emb-top -nodes emb.internal -tls -tls-server-name emb.internal
```

A `-nodes <name>` entry is resolved through the resolver the task was given, so
what makes it resolve is the deployment, not the tool. The **host** decides whether an entry is a
name, never the port: `emb.internal:6399` is the same discovery as `emb.internal`, with every
resolved record dialled on `6399`. An IP literal, and the `localhost` alias, stay one row dialled as
written — `localhost` names this machine rather than a fleet, so the default invocation keeps
rendering a single node. Rows discovered through a name verify their TLS certificate against that
name (`-tls-server-name` still overrides it) even though each row dials and is labelled by the
address it resolved to. In a Fargate fleet that
means a Cloud Map **private** namespace whose hosted zone is associated with the
**VPC the watching task runs in**: a private namespace resolves only through the
VPC resolver the task was given, so a zone associated with some other VPC
answers `NXDOMAIN` here exactly as an unregistered name does. The per-task
addresses come from **Cloud Map DNS service discovery** (`serviceRegistries` on
the service), which publishes one `A`/`AAAA` record per task — that is the name
that expands into a fleet. A **Service Connect client alias** is not that name:
it resolves to the proxy inside the **watching task's own task** rather than to
the peers, so it is monitored as one node, not as the fleet.

The error tells the two `NXDOMAIN` cases apart, because it carries the name as
queried and the resolver that answered; `dig` settles it:

```bash
# the same query, at the resolver the error named
dig @10.0.0.2 +noall +authority emb.internal
# NXDOMAIN, AUTHORITY naming the namespace's own SOA
#   → the zone is visible; the name is not registered yet, or is misspelled
# NXDOMAIN, no such SOA
#   → this VPC cannot see the zone: check the private hosted zone's VPC association
```

### Reading the process CPU plan

`emb-top` renders the live CPU budget, including a temporary
[reserve loan](configuration.md#thread-budget) under admission pressure: a
`cpu budget <N> · tokens <in use>/<N> · peak <N> · <allowance> cores (<source>)`
line under the gauges in the node dashboard, and a summed line in the cluster
view. `tokens` is admitted intra-op work: a model running at its width holds the
tokens it uses, an idle node shows `0/N`. Each node resolves its own budget and
allowance, so the fleet number is the sum of independent plans, not one shared
pool. In `-once` and `-frames` output every node section carries that node's own
`cpu_budget`, `cpu_active_tokens`, `cpu_peak_tokens`, `cpu_allowance` and
`cpu_budget_enabled`, plus each model's `workers`, `intra_op_threads` and
`cpu_thread_share`. A server that predates these fields reports no plan and the
line stays blank, rather than reading as `cpu_budget: off`.

When the gate is the limit rather than the model, the same line grows
`· queued <N> · timeouts <N>`, and `EMB.STATS` carries `cpu_admission_wait_us`
(cumulative time callers spent queueing at the gate), `cpu_admission_waiters`
(callers queueing now) and `cpu_admission_timeouts` (waits that ended without a
grant — refused at the queue bound or expired). `admission_refusals` counts the
commands the server declined with a busy reply.

`EMB.STATS` also carries the kernel's own view of CPU the process could not use:
`cpu_throttle_periods`, `cpu_throttled_periods`, `cpu_throttle_usec` (cgroup
`cpu.stat`: how many periods the group was held off the CPU and for how long)
and `cpu_steal_usec` (`/proc/stat`: stolen time). All are cumulative, so a reader
diffs two samples. They stay zero on an unthrottled host and on a platform
without cgroups, which is exactly why they matter during an incident: a
throttled or starved group cannot be fixed by tuning the layout, and no amount
of calibration will make the kernel give back the CPU it took.

`cpu_active_tokens` and `cpu_peak_tokens` count *admitted* runs. A busy gate with
those two low is queueing, not computing; if they sit at `cpu_peak_tokens ==
cpu_budget` and throughput does not scale with concurrency, the admitted width
fills the budget and runs are being served one at a time. `EMB.INFO` and the
`per_model` line in `EMB.STATS` separate the same request into `wait` (local
dispatch: waiting for a free worker or batch window), `admit`/`embed_admission_wait_us`
(waiting at the CPU gate) and `run` (`embed_run_us`, the native inference). The
run time excludes the gate wait, so `run` staying flat while `admit` grows means
the budget is the constraint, and `run` growing instead points at the model.

### Reading the sizing recommendation

Under the verdict line, `emb-top` renders an advisory **sizing** panel — `SIZING  …`
in the node dashboard and in the cluster view. Its first line names the resource
to change *and the action that changes it*; its second names the action the same
evidence rejects, with the counter that ruled it out, plus the share of the
window's cache lookups the cache answered and the CPU each uncached run cost. It
is advice, not a
verdict: it has no severity, it never raises or lowers the health status, and a
node at 100% of its budget with no errors is simultaneously `HEALTHY` and "raise
cpu_budget". Every rule has its own fixed thresholds and magnitude floors
(built-in defaults, no flags) and reads only counters the node already publishes.

| Action | Fires when | Counters it names |
|---|---|---|
| `raise cpu_budget` | the node holds ≥95% of `cpu_budget` and `cpu_admission_timeouts` grew over the window | `cpu_active_tokens`/`cpu_budget`, the timeouts |
| `raise the node's CPU entitlement` | throttling or stolen time reached ≥1% of the capacity the node had over the window (or ≥10% of the cgroup's throttle periods) *and* the node was carrying work, while it was not holding its budget | throttled/total periods, throttled and stolen time, both as a share of the window |
| `grow the cache` | a model's window evicted ≥5% of its lookups, with the window's cached share low | the model's evictions and its lookups, the cached share |
| `lower intra_op_threads` | the CPU gate holds ≥50% of the uncached tail while the node holds its budget and refused nobody | the gate's share, its mean per run, `cpu_active_tokens`/`cpu_budget` |
| `raise workers` / `widen the batch window` | session dispatch holds ≥50% of the uncached tail, at ≥1 ms per run | dispatch's share and mean per run; a model with a batch timeout is the batch window, a worker pool is the worker count |
| `take work off the model` | runs hold ≥50% of the uncached tail: the time is inference, not queueing | the runs' share, the uncached p95, and the model whose runs dominate it |
| `raise memory` | `cache_restore_headroom_bytes` is under 10% of `cache_restore_limit_bytes` and `cache_restore_skipped_memory` grew | the headroom and the limit, the skipped entries |
| `debug the growth` | the window's second half sits at least 10% and at least 8 MB above its first, while `req_rate` and the caches' bytes stay flat | the RSS rise, the load, the cache bytes |

The tail rules read the per-request phases the node now publishes: `dispatch_us`
(waiting for a session or batch window), `admit_us` (waiting at the process CPU
gate), `run_us` (ORT) and, for images, `preprocess_us` (tensor preprocessing),
each attributable to the request that paid it. A scripted evaluation reports
them only when exactly one run happened while it was in flight — its model's
counters are the model's, so under concurrency the delta would be somebody
else's work and the event stays unattributed instead. A rule
fires only when one phase holds the majority of the measured time; otherwise the
window is reported as spread. When the window is too small for the p95 to mean
anything — fewer than eight events, or fewer than three that ran — the panel says
so and recommends nothing, rather than reading one cold run as a capacity
problem. The cache's share is a share of the cache's own lookups — the answered
over the answered plus the missed — and it is named beside the hit ratio because
the ratio is the node's cumulative one while this is the window's own, so a node
whose traffic is mostly cache-served reads as busy rather than idle without the
two disagreeing about the same poll. Both are bounded by 100 because both are
counted over the lookups: a hit never reaches a session, so the requests that
ran (`total_requests`) are the smaller count and dividing by them would report
more cache-served work than the window carried. That is also why the
CPU readout is a share of the node's own capacity *and* a cost per uncached run:
on a warm node a low CPU figure is a result, not an idle process.

Repairs outrank capacity. A reservable fix — a bigger cache, a layout that stops
serializing, a model whose runs hold the tail — is named instead of more CPU or
another node, because capacity bought for work the cache can answer is capacity
wasted. Only when nothing bit-specific is wrong does the fleet answer with
capacity.

The host rule deliberately excludes a held budget: widening a node's own budget
cannot give back CPU the kernel refused, so a throttled or starved group is
named as the host's fault rather than the node's. Its magnitude floor is what
keeps an idle node with ten milliseconds of stolen time from reporting
`host is the constraint`. The memory rules are kept apart for the same reason — a
spent cache-restore headroom is bought away, a monotonic RSS rise at flat load is
a bug that no amount of memory fixes, so it is reported as unexplained rather
than as a purchase. The memory line quotes the *server's own* cache-restore
limit, never a percentage of the machine's RAM; a pod running several processes
or a sidecar will therefore under-report.

With several nodes the cluster view renders one fleet sizing line: every
resource a node binds on (a memory-limited node in a CPU-limited fleet is
reported as both, never averaged away), the fleet's CPU headroom, and the node
to inspect first. The first node named is the one bound on a resource its peers
are not, or failing that the one whose client-measured p95 is far above its
peers' while it carries comparable load; a node-count recommendation is named
last, so a node that does not look like its peers is inspected before the fleet
is grown. The named node's own action leads the line, with the phase behind its
tail (its tail is 90% admission wait), and a repair it can make suppresses the
fleet's capacity answer entirely.

In `-once` output each line carries the recommendation as single tokens:
`rec=cpu`, `rec=host`, `rec=memory`, `rec=growth` or `rec=nodes` beside the
node's own fields, and on the fleet aggregate the binding resources joined into
one (`rec=cpu+memory`) plus `rec_first=<node>` for the node to inspect first.
The node gets its own field because a fleet can have nothing binding and still
have a node worth looking at. Both are absent when there is nothing to
recommend.

The same lines carry the attribution as their own tokens, absent when there is
nothing measured: `act=` the action (`cpu_budget`, `host_cpu`, `cache`,
`intra_op_threads`, `workers`, `batch_window`, `model`, `memory`, `growth`,
`nodes`) with `act_rejected=` for the action the same evidence rejects;
`cached_pct=` the share of the window's cache lookups the cache answered (0–100,
the answered over the answered plus the missed) — the measurement the
dashboard states beside the advice, from the window's own counters rather than
the event ring's split by path; `lat_p95_run_us=` and
`lat_p95_run_n=` the p95 of the requests that ran and how many those are;
`phase=`, `phase_share=`, `phase_wait_us=`, `phase_admit_us=` and `phase_run_us=`
the window's dominant phase and its mean per run; and per model `runs=`,
`wait_us=`, `admit_us=`, `run_us=` and `cache_served_reqs=` that model's own
window. Every token the line already carried keeps its name.

### Watching a fleet

With more than one node monitored, `emb-top` renders a cluster view: a fleet
verdict, inbound/outbound totals with a rolling trend, a live **traffic chart**
(one stream line per node, coloured to match its row), a load-distribution bar,
one **ingress row per node** (inbound req/s, its share of the fleet against the
`1/N` expectation, a proportional bar and a trend sparkline), and a cross-node
**imbalance panel** that names the node to look at. Select a row with `j`/`k`
and press enter to open that node's per-model dashboard; escape returns to the
fleet. The single-node dashboard is unchanged when exactly one node is
monitored.

<!-- clusterviz:begin -->
![The emb-top cluster view: a live traffic chart of inbound req/s per node above a fleet banner, totals, load-distribution bar, one ingress row per node — inbound req/s, share of the fleet, a proportional bar and a trend sparkline — and a cross-node imbalance panel](assets/emb-top-cluster-98e79503.gif)

*Measured fleet run · 2026-10-16 · emb-top v0.4.3 · f08391a · 2 nodes · 4 models · 127.0.0.1:16379,127.0.0.1:16380. The traffic chart streams each node's inbound rate in its row's colour; the load bar and ingress rows split the fleet's inbound traffic, and the imbalance panel checks it across nodes. Re-record with `just website-clusterviz`.*
<!-- clusterviz:end -->

- `-node` is repeatable and `-nodes` is comma-separated; `-addr` stays a
  compatibility alias for a single node, and the `localhost:6379` default
  applies only when no node flag is given. Each entry is `host:port`, a bare
  `host` (default port 6379), or a DNS name. A bare name is expanded to one row
  per address record and re-resolved every 30s and immediately after a node
  goes unreachable, so an autoscaled node joins without restarting `emb-top`.
- Each node is polled on its own connection with its own event cursor, so a
  stalled node never delays another node's poll or the frame; its row keeps the
  last known values and how long ago they were sampled.
- Rows keep a stable first-seen order and never follow traffic. A node that
  stops resolving is marked **orphaned** while it still answers, and leaves the
  fleet only once it is both unresolved and unreachable for a grace period.
- A node that answers but receives no traffic is **idle**, distinct from
  **unreachable**. The header reports membership and traffic separately
  (`discovered · receiving traffic · idle · orphaned`).
- `emb-top` cannot see which nodes the *clients* were configured with — clients
  round-robin their own `url` list without consulting DNS — so an idle node is
  never called unbalanced, expected share is always `1/N`, and DNS weights are
  ignored. The fleet verdict is driven only by actionable cross-node signals:
  unreachable or auth-refusing nodes, a node far slower than the fleet median,
  a cold cache after a restart, and load spread beyond what the node count
  explains. The fleet **sizing** line beside it is advisory and separate: see
  [Reading the sizing recommendation](#reading-the-sizing-recommendation).
- A fleet of one (including the default `localhost:6379`) renders the original
  single-node dashboard, and `-once` / `-frames` keep their single-node output.
  With several nodes, `-once` prints the fleet aggregate followed by one
  `node:<label>` section per node, and `-frames` streams the fleet frame.

Keys: `q` quit · `p`/space pause · `r` reset window · `j`/`k` scroll models,
and select a node row in the fleet view · `enter` open the selected node ·
`esc` back to the fleet · `?` help. Flags: `-addr`, `-node`, `-nodes`,
`-interval`, `-password`, `-tls`, `-tls-server-name`, `-window`,
`-once -samples N`, `-frames`. `-frames` is the headless streaming mode: it
prints one complete, coloured frame per interval, so another process can render
the dashboard live without a terminal (the sandbox's read-only `/stats` view is
built on it). Prefer the `EMB_TOP_PASSWORD` environment variable over
`-password` (command-line arguments are visible in process listings); sending a
password to a non-loopback address without `-tls` prints a warning. Terminal:
UTF-8; a color-capable terminal is recommended.

It ships inside the Docker image (`/usr/local/bin/emb-top`) and the
`emb-server` gem (`bin/emb-top`). It requires no `onnxruntime` — it is a pure
RESP client and builds with `CGO_ENABLED=0`.

## Load: emb-stress

`emb-top` observes a fleet; `emb-stress` drives one. It takes the **same server
configuration the fleet was started with** (so the models exercised, their
dimensions and their maximum lengths come from the fleet's own contract), a
**target** that is one `host:port` or a DNS name, expands the name into the node
set behind it, reconciles the configured models against what each node reports,
and then offers synthetic embedding load to every node at each level in turn. It
is a pure RESP client — no model, no ONNX Runtime, `CGO_ENABLED=0` — so it runs
from anywhere `emb-top` does: it rides in the release tarball beside `emb` and
`emb-top`, at `/usr/local/bin/emb-stress` in the Docker image, and as
`bin/emb-stress` in the `emb-server` gem.

```bash
# a local fleet, four levels of concurrency, 6s per level with a 2s warm-up
emb-stress -config server.yaml -target 127.0.0.1:6379 -levels 1,2,4,8 -dwell 6s -warmup 2s

# a name expands to one endpoint per address record, driven concurrently
emb-stress -config server.yaml -target emb.internal -levels 1,2,4

# machine-readable, for a script or a record
emb-stress -config server.yaml -target emb.internal -json

# the same thing through the justfile (builds bin/emb-stress first)
just stress server.yaml 127.0.0.1:6379 1,2,4 10s 3s
```

The result reports, **per endpoint and for the fleet**, the offered load, the
completed requests per second, the p50/p95/p99 latency and the error count, at
every level. The latency is the client's own send-to-reply measurement; no
server counter is substituted for it. The fleet aggregate sums the endpoints'
work and recomputes the percentiles over every endpoint's samples, so one slow
node shows up in its own section instead of hiding in the average.

### What a run actually does

- **Levels are closed-loop.** Each level fixes a worker count per endpoint and
  each worker sends its next request only when the previous reply arrived, so no
  arrival scheduler is needed and the server's own batcher still sees the
  concurrency. The reported knee is a knee, not an SLO guarantee: there is no
  open-loop mode and no target rate.
- **Each level is held before it is measured.** A level runs for `-dwell`, and
  the leading `-warmup` is discarded, so its numbers describe a fleet that has
  settled — caches filled, queue at its steady depth. Throughput is drawn from
  the settled window only.
- **Every worker gets its own connection.** A RESP socket carries one request
  and one reply at a time; workers sharing one would interleave their writes and
  reads and the run would report the corruption as load.
- **Texts are generated from the seed, not from a corpus.** Each text's length
  comes from a length class derived from the configured `max_length` (an eighth,
  a quarter, a half and the whole of it), so two runs with the same `-seed`
  offer the same request set. `-corpus <file>` replaces generation with one text
  per line. The classes are **word counts, not token counts**: the tokenizer is
  in-process only, so a client cannot count tokens, and any client-side token
  figure would be an invention. The server reports the token count; `emb-top`
  reads it. That split is the point of having both tools.
- **A pair that fails reconciliation is named, not exercised.** For each
  (endpoint, model) the run compares the configuration with what the endpoint
  reports: a model the endpoint does not report, a model whose status is not
  `ready` (the server is still loading it), or a dimension that disagrees — with
  the configuration when it states one, and with the rest of the fleet when it
  does not, since a model's dimension may be auto-detected at load — keeps that
  endpoint out of the workload and is listed under `NOT EXERCISED`. A run that
  exercised nothing exits non-zero rather than presenting an empty fleet as a
  result. **Start the fleet before the run**: a node still initializing a model
  is named as `status "uninitialized": not ready to serve`.
- **One target per run.** `-target` takes a single specification; a DNS name is
  how one run covers many nodes. DNS weights are ignored and workers are split
  evenly, for the same reason `emb-top` reads them as equal: the offered share
  and the observed share must stay comparable.

### Pairing it with emb-top

Run both against the same target and the two agree. `emb-top` reports each node's
*observed* share of the fleet; `emb-stress` reports the *offered* share, so a
node that is offered its 1/N and serves less is a node to look at.

```bash
# watch the fleet while the run drives it
emb-top -node emb.internal -interval 1s &
emb-stress -config server.yaml -target emb.internal -levels 1,2,4

# the fleet's sizing advice, from the counters the run pushed up
emb-top -node emb.internal -once -samples 10 -interval 1s   # … rec=cpu
```

What to read off the pair: the level where throughput stops rising is the knee;
if `emb-top`'s sizing line says `cpu budget is the limit` at that point, the CPU
budget is what binds and the answer is more nodes; if it says
`host is the constraint`, the host is throttling or stealing CPU and no amount
of budget will help; if it says `memory: cache-restore headroom`, the cache's
restore limit is nearly spent. `emb-stress`'s own per-node latency percentiles
say which node to look at first, and `emb-top`'s fleet sizing line says the same
thing from the observed side.

The measured figure this section's claims are drawn from is one such run against
a two-node fleet, both tools on the same target:

<!-- stressviz:begin -->
![The emb-stress report of a 2-node fleet: the fleet and per-endpoint sections, one level line each with offered, completed, p50/p95/p99 and errors](assets/stressviz-1261d8dd.gif)

*Measured run · 2026-10-16 · emb-stress v0.4.3 · f08391a · 2 endpoints · 4 models · localhost. `emb-stress` offered the load to 2 endpoints at levels 1,2,4,8 (12s per level, leading 4s discarded, seed 3) and reported per level and per endpoint — level 1 28.5 req/s · p95 137.7ms; level 2 36.1 req/s · p95 213.9ms; level 4 53.1 req/s · p95 280.1ms; level 8 53.9 req/s · p95 490.3ms — while `emb-top` observed the same fleet: [::1]:6379 offered 50%, served 50%; 127.0.0.1:6379 offered 50%, served 50%; the fleet's own sizing advice during the run: `[::1]:6379: take work off the model — bge-small: runs hold 100% of the uncached tail (p95 138.5ms) (its tail is`; `[::1]:6379: take work off the model — bge-small: runs hold 100% of the uncached tail (p95 138.8ms) (its tail is`; `[::1]:6379: take work off the model — bge-small: runs hold 100% of the uncached tail (p95 141.2ms) (its tail is`; `[::1]:6379: take work off the model — bge-small: runs hold 100% of the uncached tail (p95 138.9ms) (its tail is`; `[::1]:6379: take work off the model — bge-small: runs hold 100% of the uncached tail (p95 216.4ms) (its tail is`; `[::1]:6379: take work off the model — bge-small: runs hold 100% of the uncached tail (p95 219.7ms) (its tail is`; `[::1]:6379: take work off the model — bge-small: runs hold 99% of the uncached tail (p95 217.7ms) (its tail is 9`; `[::1]:6379: take work off the model — bge-small: runs hold 95% of the uncached tail (p95 279.9ms) (its tail is 9`; `[::1]:6379: take work off the model — bge-small: runs hold 90% of the uncached tail (p95 317.1ms) (its tail is 9`; `[::1]:6379: take work off the model — bge-small: runs hold 87% of the uncached tail (p95 317.1ms) (its tail is 8`; `[::1]:6379: take work off the model — bge-small: runs hold 84% of the uncached tail (p95 295.3ms) (its tail is 8`; `[::1]:6379: take work off the model — bge-small: runs hold 82% of the uncached tail (p95 324.2ms) (its tail is 8`; `[::1]:6379: take work off the model — bge-small: runs hold 80% of the uncached tail (p95 324.2ms) (its tail is 8`; `[::1]:6379: take work off the model — bge-small: runs hold 78% of the uncached tail (p95 324.2ms) (its tail is 7`; `[::1]:6379: take work off the model — bge-small: runs hold 76% of the uncached tail (p95 317.1ms) (its tail is 7`; `[::1]:6379: take work off the model — bge-small: runs hold 75% of the uncached tail (p95 317.1ms) (its tail is 7`; `[::1]:6379: take work off the model — bge-small: runs hold 74% of the uncached tail (p95 317.1ms) (its tail is 7`; `[::1]:6379: take work off the model — bge-small: runs hold 72% of the uncached tail (p95 324.2ms) (its tail is 7`; `[::1]:6379: take work off the model — bge-small: runs hold 72% of the uncached tail (p95 322.1ms) (its tail is 7`; `[::1]:6379: take work off the model — bge-small: runs hold 70% of the uncached tail (p95 345.8ms) (its tail is 7`; `[::1]:6379: take work off the model — bge-small: runs hold 70% of the uncached tail (p95 388.0ms) (its tail is 7`; `[::1]:6379: take work off the model — runs hold 69% of the uncached tail (p95 413.1ms) (its tail is 69% run wait`; `[::1]:6379: take work off the model — runs hold 68% of the uncached tail (p95 507.6ms) (its tail is 68% run wait`; `[::1]:6379: take work off the model — runs hold 67% of the uncached tail (p95 507.6ms) (its tail is 67% run wait`; `[::1]:6379: take work off the model — runs hold 67% of the uncached tail (p95 523.2ms) (its tail is 67% run wait`; `[::1]:6379: take work off the model — runs hold 66% of the uncached tail (p95 523.2ms) (its tail is 66% run wait`; `[::1]:6379: take work off the model — runs hold 66% of the uncached tail (p95 523.5ms) (its tail is 66% run wait`; `[::1]:6379: take work off the model — runs hold 65% of the uncached tail (p95 523.5ms) (its tail is 65% run wait`; `[::1]:6379: take work off the model — runs hold 65% of the uncached tail (p95 526.0ms) (its tail is 65% run wait`; `[::1]:6379: take work off the model — runs hold 64% of the uncached tail (p95 526.0ms) (its tail is 64% run wait`; `[::1]:6379: take work off the model — runs hold 64% of the uncached tail (p95 527.0ms) (its tail is 64% run wait`. Re-record with `just website-stressviz`: `./bin/emb-stress -config website/tools/topviz/models.yaml -target localhost -levels 1,2,4,8 -dwell 12s -warmup 4s -seed 3`.*
<!-- stressviz:end -->

Hovering or focusing a node in the fleet graph previews that node's last five minutes of request traffic, with current rate, share, p95 and health, without leaving the fleet. The node view leads with its own action block: the node's advice and the headroom, admission-timeout and p95 facts behind it, or an explicit no-action statement.
