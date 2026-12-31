# emb — Ruby client

[![emb gem](https://img.shields.io/gem/v/emb?logo=rubygems&color=red&label=emb)](https://rubygems.org/gems/emb)

Thin Ruby wrapper for [emb](https://github.com/elcuervo/emb), a Redis-compatible embedding server. Auto-decodes float32 binary responses to Ruby arrays.

## Installation

Add to your Gemfile:

```ruby
gem "emb"
```

Or install globally:

```bash
gem install emb
```

## Setup

The client connects to an emb server via the Redis protocol (RESP2). Configure with a URL,
host/port, or rely on defaults and environment variables:

```ruby
require "emb"

# URL (Redis URL format)
Emb.setup(url: "redis://localhost:6379")

# Or individual params
Emb.setup(host: "localhost", port: 6379)

# Or rely on defaults
Emb.setup
```

### Configuration sources (priority order)

1. Explicit `url:` or `host:`/`port:` arguments
2. `EMB_URL` environment variable
3. Default: `redis://localhost:6379`

### Global configuration

Every client (`Emb.setup`, `Emb.new`, and the lazily-created default client) inherits a
shared global `Emb::Config` value object set with `Emb.configure`. Settings
resolve in this order — the first one wins:

1. **Explicit per-call option** (`Emb.setup(pool: 10)`)
2. **`Emb.configure` value**
3. **Built-in default**

```ruby
Emb.configure do |c|
  c.pool = 8
  c.lazy = :multi   # defer and coalesce embed calls app-wide
end

Emb.configuration   # => the shared Emb::Configuration
Emb::Client.new(pool: 20)  # per-call still wins
```

`EMB_URL` remains the only environment variable (connection URL fallback, as before);
`Emb.configure { |c| c.url = ... }` or an explicit `url:` override it.

### Out-of-the-box defaults

The shipped defaults are benchmark-derived (see `BENCHMARK.md`) with secure-by-default
network behavior: **eager execution by default** (`lazy: false` — every `Emb[:model][t]`
sends one `EMB` round trip), pool `5`, pure-Ruby RESP driver, `protocol: 2`,
`read_timeout`/`write_timeout` both **10s**, and `reconnect_attempts: 0`. `protocol: 2`
is the only supported value: the gem speaks RESP2 and does not decode the RESP3 maps the
server emits for `EMB.MODELS`, `EMB.STATS`, `EMB.INFO`, and `CONFIG GET`, so setting any
other value raises `ArgumentError`. Opt into
coalescing with `lazy: :multi` or concurrent fan-out with `lazy: :batch` — globally via
`Emb.configure { |c| c.lazy = :batch }` or per client with `Emb.new(lazy: :batch)`.

**Why the timeout and reconnect defaults matter:** batched `EMB.MULTI` (up to 512 pairs)
can take over a second of inference on a shared CPU, and redis-client's silent default is
1.0s — a slower reply times out. The gem therefore defaults to an explicit 10s timeout
and `reconnect_attempts: 0`: a failing batch fails closed after one attempt and raises
`Emb::ServerError` (see [Lazy batching](#lazy-batching)). Set
`Emb.configure { |c| c.reconnect_attempts = 2 }` and redis-client re-sends
**connection and protocol failures** up to that many extra times before the batch fails
closed — each re-send re-runs server inference, so keep the budget small. Operation
errors (unknown model, auth, bad pairs) are never retried, and neither are **read
timeouts**: redis-client treats `ReadTimeoutError` as terminal, and re-sending a timed-out
command could duplicate inference the server already did. `lazy: :batch` shares
additionally retry a refused connection on the next configured instance. Raise the
timeouts if you raise `batch_size`. `reconnect_attempts` also accepts an Array of
per-retry delays (a redis-client passthrough); each entry grants one retry and counts
toward `Emb::ServerError#attempts`.

### Connection pool

```ruby
Emb.setup(url: "redis://localhost:6379", pool: 10)
```

The default pool size is **5**. The client keeps `pool` persistent connections per
emb **instance** and routes commands through them **in round-robin order** —
consecutive commands use different connections instead of reusing one hot connection.
Selection is **work-conserving**: a command takes the next *available* connection and
never waits behind a busy one while another connection is free, so an occasional slow
inference cannot stall commands that another connection could serve. A released
connection returns to the tail of the free queue, so sequential commands still rotate
in order.

`url` also accepts an **array of instances** (interchangeable replicas serving the same
model set); commands then round-robin across instances first, then across connections
within the selected instance:

```ruby
Emb.setup(url: ["redis://emb-a:6379", "redis://emb-b:6379", "redis://emb-c:6379"], pool: 5)
```

Each url gets its own pool of `pool` connections, so `pool: 5` with three urls maintains
15 connections total. If an instance refuses a connection **before a command is sent**
(connection refused/unreachable), the command is retried on the next instance — this is
why `reconnect_attempts` stays `0`: a retry after a *sent* command could duplicate
inference, but a never-sent command is safe to move elsewhere.

This matters when emb runs as a pool of instances behind a **connection-level load
balancer** (AWS Service Connect, an NLB, or Envoy): the balancer assigns each
keep-alive connection to exactly one instance for its lifetime, so relying on a
single connection would pin all of a process's embedding traffic to one instance —
and queue it there even while other instances sit idle. Round-robin spreading across
`pool` connections spreads traffic across up to `pool` instances, so set `pool` to
**at least your expected emb instance count** (e.g. `pool: 10` for 10 instances).

Round-robin cannot move an existing TCP connection to a new replica. If a
long-lived pool stays uneven after scaling out, opt into periodic reassignment:

```ruby
Emb.configure { |c| c.connection_lifetime = 300 } # seconds, example only
```

Each socket gets a random lifetime between half and all of the configured
interval. The next checkout after expiry closes the old socket **before**
sending a command. The normal connection setup runs again; no in-flight
request is interrupted or replayed. No background timer runs. Use a positive
number of seconds, `:adaptive` or `nil` (default; `Emb.new(connection_lifetime: nil)`
also overrides global rotation). New connections can land on the same replica.

`Emb.new(connection_lifetime: :adaptive)` rotates only sockets that repeatedly
serve slow single-text `EMB` requests. It measures successful calls after
checkout, ignoring replies under 5 ms (likely cache hits). Each pool learns a
rolling average per model. After four observations, a call counts as slow if
it exceeds that average by both 35% and 15 ms. Two slow calls in the socket's
last four measured calls retire it on its next checkout. A pool of one stays
persistent. No probes or retries are added.

Adaptive rotation cannot discover an idle replica if existing connections
are equally fast. Use a timed lifetime when guaranteed turnover matters.
Leave rotation off for direct endpoints or well-balanced pools: reconnecting
costs a handshake and can make a balanced split less even.

Commands beyond the pool's parallelism do **not** time out: when `pool` commands are
already in flight, later commands wait for the first connection to free
(there is no checkout timeout — unlike the previous pool's 5s
`ConnectionPool::TimeoutError`). Only the wait for a free pool connection is
unbounded — once a command runs, `RedisClient`'s `connect_timeout`,
`read_timeout`, and `write_timeout` still apply. For inference workloads this
lets commands ride out token-budget batching instead of erroring.

Locally (a single server) only the backend selection is identical whatever the
pool size — every command reaches the same server. The pool size still controls
how many persistent connections the client holds and how many commands run in
parallel. The pool is usually not the bottleneck for
inference-bound workloads (small pools are fine); it becomes a knob at high
concurrency on a multi-model box — see [Performance](#performance). Up to `pool`
commands run in parallel; beyond that, commands wait for the first connection to
free rather than blocking on a specific busy one, so size `pool` to your expected
concurrency.

### Authentication

If the server is configured with a password, include it in the URL:

```ruby
# Password as URL userinfo
Emb.setup(url: "redis://:hunter2@localhost:6379")
```

The `RedisClient` gem handles `AUTH` automatically on connect when a password
is embedded in the URL. This works correctly with connection pooling — every
connection in the pool authenticates on creation.

Manual authentication is also possible but not recommended for pooled connections:

```ruby
Emb.send_command("AUTH", "hunter2")  # only authenticates one connection
```

### Redis client options

Any `RedisClient` option can be forwarded through `Emb.setup` or `Emb.new`:

```ruby
Emb.setup(
  url: "redis://localhost:6379",
  pool: 10,
  connect_timeout: 2,
  read_timeout: 10,
  write_timeout: 5,
  reconnect_attempts: 5,
  ssl: true,
  ssl_params: { verify_mode: OpenSSL::SSL::VERIFY_PEER },
  driver: :hiredis,
  inherit_socket: true
)
```

See the [redis-client documentation](https://github.com/redis-rb/redis-client) for
all available options. Only `pool`, `lazy`, `batch_size`, `text_packing`, and
`max_image_batch_bytes` are handled by the gem — everything else passes through
to `RedisClient.new`.

## Instance-based clients

Create independent clients to connect to multiple servers or use different configurations:

```ruby
default = Emb.setup(url: "redis://localhost:6379")
other   = Emb.new(url: "redis://:hunter2@10.0.0.1:6380")

default.ping  # => "PONG"
other.ping    # => "PONG"
```

Each client has its own connection pool and model proxy registry:

```ruby
c1 = Emb.new(url: "redis://server1:6379")
c2 = Emb.new(url: "redis://server2:6379")

c1[:minilm] != c2[:minilm]  # separate proxies
```

### Global convenience API

When you don't need multiple clients, use the module-level methods:

```ruby
Emb.setup

Emb[:minilm]["hello"]   # proxy access
Emb.models               # list models
Emb.info(:minilm)        # model info
Emb.stats                # server stats (Hash of key => value)
Emb.help                 # command reference
Emb.ping                 # health check
Emb.ready?               # true only when EMB.READY answers OK (false when not ready or unreachable)
Emb.ready                # status string: "OK", or the server/connection error text
```

These all delegate to a lazily-initialized default client. No explicit `setup` call
is required for simple cases — the default client connects to `redis://localhost:6379`
automatically.

## Server info & config

> **Per-instance data.** `Emb.server_info`, `stats`, `info`, and `config` read
> from ONE instance, and with round-robin connection selection that instance
> may change between calls (with `pool: 1` it never does) — each call is a
> sample. `Emb.config[key] = value` mutates one (arbitrary) instance. Use
> per-connection queries if you need a specific or aggregated view.

The server exposes Redis-style `INFO` and `CONFIG` commands; the gem wraps them.

### `Emb.stats` — server statistics as a hash

`EMB.STATS` is decoded into a Symbol-keyed Hash with values as the server sent them
(RESP integers stay Integer, everything else String):

```ruby
Emb.stats
# => {uptime_secs: 3, total_requests: 0, active_requests: "0", total_tokens: 0,
#     total_errors: 0, models_loaded: 1, per_model: "minilm: req=0 avg=0us tok=0 ...",
#     cache_hits: 0, cache_misses: 0, cache_evictions: 0}
```

> **Breaking change (gem ≥ next release):** `Emb.stats` used to return the raw
> RESP array (`["uptime_secs", 3, "total_requests", 0, ...]`). It now returns the
> Hash above. Callers using `stats.each_slice(2)` or array indexing must migrate.

### `Emb.server_info` — sectioned INFO, parsed

The Redis-style `INFO` reply is parsed into a nested Hash. **No arguments = all
sections**; pass section names to filter (`:server`, `:cache`, `:keyspace`, `:stats`, `:memory`, `:cpu`, `:clients`):

```ruby
Emb.server_info
# => {Server: {redis_version: "0.2.4", emb_version: "0.2.4", uptime_secs: "7", ...},
#     Cache: {cache_hits: 0, cache_misses: 0, cache_hit_rate: "0.0%", ...},
#     Keyspace: {db0: "model=minilm,keys=0,hits=0,misses=0,hit_rate=0.0%"},
#     Memory: {used_memory_rss_bytes: 262438912, used_memory_heap_bytes: 154960,
#              goroutines: 4, total_system_memory_bytes: 25769803776},
#     CPU: {used_cpu_user_usec: 188900, used_cpu_sys_usec: 50462, gomaxprocs: 10}, ...}

Emb.server_info(:memory, :cpu)   # live process resources only
```

### `Emb.config` — hot config read & change

`Emb.config` is a Hash-like live view of the server's runtime configuration
(backed by `CONFIG GET` / `CONFIG SET`). **Note:** the former `Emb.config` alias
for `Emb.setup` is gone — use `Emb.setup` to configure the client.

```ruby
Emb.config.to_h                          # all parameters
# => {"cache" => "auto", "cache_file" => "", "cache_save" => "", "listen" => ":6379",
#     "password" => "", "models" => "minilm,bge", "tls_cert" => "", "tls_key" => ""}

Emb.config['cache']                      # exact key => String value
# => "auto"
Emb.config['cache*']                     # glob => Hash of matching parameters
Emb.config['listen']                     # unknown key => nil

Emb.config['cache'] = '100MB'            # live change; returns "OK"
Emb.config['cache_file'] = '/var/lib/emb/cache.rdb'
```

Values are Strings (config is text, not metrics) and round-trip into writers
unchanged. `cache` resizes immediately, `cache_file`/`cache_save` apply at the
next snapshot save, `password` affects new connections. Errors surface as
exceptions (`RedisClient::CommandError`): read-only parameters (`listen`, `tls_*`,
`models`), invalid values, and `NOAUTH` on password-protected servers are not
swallowed.

### Cache lifecycle commands

When server-side caching is enabled, the Ruby client exposes the lifecycle
commands on module, instance, pooled, and round-robin clients:

```ruby
Emb.cache_flush             # all models; => removed entry count
Emb.cache_flush(:minilm)    # one model; => removed entry count
Emb.save_cache              # => "OK" once the background save is accepted

Emb.stats[:cache_snapshot_in_progress] # 0 or 1
Emb.server_info(:cache)                # completion, failure, restore limits
```

Snapshot persistence is configured on the server with `cache_file`,
`cache_load`, `cache_save`, `cache_save_on_shutdown`, `cache_restore_limit`,
`cache_restore_reserve`, and `cache_save_rate_limit`. Automatic saves keep
serving inference and control commands while encoding and I/O run in the
background. Snapshot files include original input text and embeddings; use
protected/encrypted storage where appropriate and treat them as disposable
warm-start data rather than a durable database.

## Usage

### Single text

```ruby
result = Emb[:minilm]["hello world"]
# => [0.0123, -0.0456, 0.0789, ...]  (384 floats)
```

With an instance-based client:

```ruby
client = Emb.new(url: "redis://localhost:6379")
result = client[:minilm]["hello world"]
```

### VALUE format (RESP decimal reply)

By default the server replies with the compact float32 binary wire and the gem
unpacks it. Pass `format: :values` to send the RedisAI-style `VALUES` keyword
and get the server's self-describing envelope back: `dtype`, `shape`, and the
embedding values as decimal floats (the float64 widening the server stores, so
`unpack` is not needed). Single texts return the envelope with flat `values`;
multiple texts group the values per text (rows of `shape`).

```ruby
Emb[:minilm]["hello world", format: :values]
# => { dtype: "FLOAT", shape: [1, 384], values: [0.0123, -0.0456, ...] }

Emb[:minilm]["hello", "world", format: :values]
# => { dtype: "FLOAT", shape: [2, 384], values: [[...], [...]] }
```

The batch loaders accept the same keyword; mixed formats within one batch
raise `ArgumentError`.

> **RESP3 note:** the server emits the decimal values as typed RESP3 doubles when
> the connection negotiated `HELLO 3` and as decimal bulk strings otherwise.
> The gem speaks RESP2 (binary default, decimal `values` opt-in) and does not
> parse RESP3 replies itself — connect with a RESP3-capable client to use the
> typed doubles on the wire.

### Multiple texts

```ruby
results = Emb[:minilm]["hello", "world"]
# => [[0.0123, ...], [-0.0456, ...]]
```

### Multi-model queries

Send texts to different models in one round trip:

```ruby
results = Emb.multi do |m|
  m[:minilm]["hello"]
  m[:bge]["world"]
end
# => [[0.0123, ...], [-0.0456, ...]]
# Results are unpacked from float32 binary — same format as single embeddings
```

Works the same on instance clients:

```ruby
client.multi do |m|
  m[:minilm]["hello"]
  m[:bge]["world"]
end
```

### Images

`Emb[:clip].image(bytes)` embeds one or more raw encoded images (JPEG, PNG, GIF,
WebP). The bytes go on the wire unchanged as a binary RESP bulk; an IO argument
is read fully, and URLs are never fetched.

```ruby
Emb[:clip].image(File.binread("cat.jpg"))
# => {"embedding" => [0.0123, ...]}

Emb[:clip].image(io1, io2)                      # several images → Array of Hashes
Emb[:dino].image(bytes, outputs: ["patches"])   # narrow the projection
Emb[:clip].image(bytes, format: :values)        # dtype/shape/values envelope
```

Each reply is keyed by the model's configured output names; a failed or
truncated slot is `nil`.

Under `lazy: :multi` or `lazy: :batch` an image call defers like an embed:
creating it sends nothing, forcing it resolves it. Deferred calls coalesce only
when they share the model, reply format and `outputs:` projection; each
compatible group is sent as one `EMB.IMG`. Compatible groups are serial under
`:multi` and concurrent under `:batch`. Deferred mode captures the bytes at call
time (an IO is read immediately), so mutating the string or closing the IO
afterwards cannot change the request.

Two limits bound one deferred scope, both enforced before a call is queued:

- `batch_size` image payloads across the scope (default 512);
- `max_image_batch_bytes` encoded bytes across the scope (default 32 MiB, the
  server's per-image cap), set globally with
  `Emb.configure { |c| c.max_image_batch_bytes = 64 * 1024 * 1024 }` or per
  client with `Emb.new(max_image_batch_bytes: ...)`.

A call that would exceed either raises `Emb::ImageBatchLimitError` naming the
limit; that image is neither queued nor sent. The bound is released with the
request/job batch scope, including when the scope raises.

### Multi-model image batches

Image calls join the same eager `Emb.multi` block as text. The call is the same
`image` method, so single and multi sends accept identical options:

```ruby
Emb.multi do |m|
  m[:clip].image(File.binread("cat.jpg"))
  m[:dino].image(File.binread("cat.jpg"))
end
# => [{"embedding" => [...]}, {"embedding" => [...], "patches" => [...]}]
```

The block sends one `EMB.IMGMULTI` for image calls that share the format and
`outputs:` projection (separate commands otherwise), and the text `EMB.MULTI`
when the block also holds text pairs. Results come back in submission order, one
Hash per image, with `nil` for a failed or truncated pair. Bytes are binary-safe
and never URL-fetched. `format: :values` addresses each image's envelope and,
like the server, also carries that pair's `model` tag; `outputs:` is per call.
Server-side image count and byte caps still apply — a truncated pair comes back
as `nil`, not an error. Like the text block, `Emb.multi` is always eager, even on
a `lazy:` client.

### Script replies

`Emb.eval` / `Emb.evalsha` run a Lua script against a model (KEYS = texts,
ARGV = args) and parse replies through the RESP grammar — hashes, arrays,
strings, errors. Unlike the embed path, a scripted reply has no fixed shape,
so packed vectors are **not** auto-decoded: a `float32_bytes` reply comes back
as the raw bulk String. Decode it per call with the `decode:` keyword:

```ruby
sha = client.script.load(:siglip2, siglip_source)

# decode: :f32 — the reply is a packed float32 vector (or a numeric array)
vec = client.evalsha(:siglip2, sha, ["a photo of a cat"], ["normalize"], decode: :f32)
# => [0.0123, -0.0456, ...]  768 floats

# multi-text replies decode each element
vecs = client.evalsha(:siglip2, sha, ["a", "b"], ["normalize"], decode: :f32)
# => [[0.0123, ...], [-0.0456, ...]]

# decode: {field => :f32} — structured replies decode a named field
out = client.evalsha(:siglip2, sha, ["a"], ["normalize"], decode: { embedding: :f32 })
# => {"dim" => 768, "embedding" => [0.0123, ...]}
```

`decode:` defaults to `nil` (no decoding, exactly today's behavior). Supported
modes are `:f32` and `{field => :f32}`; anything else, or a reply that is not
actually a float vector / hash at the decodable position, raises
`ArgumentError`. A raw bulk can always be decoded by hand with
`reply.unpack("e*")`.

### Lazy batching

`lazy` has three modes. `false` (the default) is eager: one `EMB` per call. `:multi`
defers, coalesces a scope into one `EMB` (single-model) or one `EMB.MULTI`
(mixed-model), and sends those chunks **serially**. `:batch` also defers but never
sends `EMB.MULTI`: a resolving scope is split into one plain `EMB <model> <text>...`
share per model (chunked by `batch_size`), and every share — including **each
deferred `eval`/`evalsha` call** — is dispatched concurrently, so a batch whose
pieces take 60ms and 10ms completes in roughly the slowest share (~60ms) instead of
the sum (~70ms).

Shares fan out across the configured instances (one share per instance when the
share count allows) or across the instance's pool connections when a single url is
configured. Either mode fans out as soon as a scope resolves into more than one
share — a two-model scope runs concurrently even when it fits in one `batch_size`
chunk. Deferred image calls join the same scope (see [Images](#images)): they
coalesce per model/format/projection and are bounded by `batch_size` and
`max_image_batch_bytes`. Deferred work is powered by the
[batch-loader](https://github.com/exAspArk/batch-loader) gem:

```ruby
Emb.setup(lazy: :multi)  # or :batch — Emb[:minilm] now defers

users = User.all # some application objects

# Create loaders first...
l1 = Emb[:minilm]["hello"]
l2 = Emb[:minilm]["world"]
l3 = Emb[:bge]["bonjour"]

# ...then consume them. :multi sends ONE EMB (single-model scope) or ONE
# EMB.MULTI (mixed-model scope) serially; :batch sends TWO concurrent plain EMB
# commands (one per model) instead.
l1.sum  # => 12.345
l2.sum  # => -0.678
l3.sum  # => 3.141
```

`eval` and `evalsha` honor the same mode: eager under `false`, deferred under
`:multi` (sent one after another after the coalesced embeds) and `:batch` (each
call is its own share, dispatched alongside the `EMB` shares). `decode:` applies
when the value resolves, with the same results and errors as the eager path.

> **Breaking change (gem ≥ next release):** under a deferred mode `eval`/`evalsha`
> return a lazy value instead of sending immediately, so callers that set
> `lazy: :multi`/`:batch` and expect a plain Hash/Array/String back at call time
> must force that value (or use an eager client). The explicit `Emb.multi { }`
> block API is unaffected.

Each lazy value materializes to the same shape as the eager API: a single text
yields an `Array<Float>`, multiple texts yield `Array<Array<Float>>`. For explicit
composition that always sends immediately regardless of mode, use `Emb.multi { }`
(see [Multi-model queries](#multi-model-queries)).

A deferred call — and each entry of an `Emb.multi` / `client.multi` block —
captures its arguments when it is made: the texts, the image bytes (copied to a
fresh `ASCII-8BIT` String; the caller's object is never re-tagged), the `format`,
and the `outputs:` projection. Mutating a String after the call therefore cannot
change what is sent. Identical deferred calls still coalesce into one wire
payload by design; every caller resolves from that single command.

The batch executes in the current thread's scope; the Rack/ActiveJob middleware
clears that scope after every request/job (`Emb::BatchScope`), so deferred work
can never accumulate across requests (in eager mode there is nothing to clear).

**Fail-closed batches.** If a batch command fails — a timeout, an operation error, or in
`:batch` mode a share failure after pre-send retries are exhausted — the batch raises
**`Emb::ServerError`** to the code that first used it, and every deferred item of that
batch is removed from the scope — retrying (or using other items of the failed batch)
**does not re-send the batch**. The error's `cause` is the
underlying redis error (`RedisClient::ReadTimeoutError`, `RedisClient::CommandError`, ...)
and its message includes the model(s), text count, and attempt count. Transient failures
(timeout, connection error, protocol error) re-send up to `reconnect_attempts` extra
times when that option is set above 0 (default 0 = a single attempt); operation errors
are never retried. A non-redis error raised by the batch call itself (e.g. a `TypeError`
from bad arguments) is a local bug, not a server failure: the batch's pending items are
still cleared, but the original error is re-raised. This
prevents a slow server from turning one failed batch into endless duplicate work
(retries re-running the whole batch) or growth of the pending set across retries.
Pair-level failures the server reports as `null` (MGET semantics) are unaffected.

A single-client window whose every share fails — the `lazy: :multi` case, and a
`:batch` scope that resolves to a single share — keeps the fail-closed contract above:
it raises and its items resolve to `[]` afterward. Every other window isolates failures
per share: healthy shares resolve normally and the force does **not** raise for a
sibling's failure, while every item of the failed share raises that share's
`Emb::ServerError` (same message and `cause`) on each use, without re-sending. That
holds across clients too: when two clients defer in one window and both commands fail,
forcing one returns that client's own error, never the other's, and a two-model
`:batch` scope that defers `siglip2` and `hyperclusters` no longer loses the healthy
model's value.

> **Breaking change (gem ≥ next release):** a failed batch raises `Emb::ServerError`
> instead of the raw `RedisClient::*` error. Rescue `Emb::ServerError` and read `cause`
> for the original error. Eager `Emb.multi` and the `lazy: false` path are unchanged.

> **Breaking change (gem ≥ next release):** under a deferred mode, a share failure no
> longer fails the force for its siblings: a failed share's items raise
> `Emb::ServerError` on every use instead of resolving to `[]`, and only a single-client
> window where nothing was delivered still raises fail-closed. Concurrent `:batch` share
> isolation is unchanged.

```ruby
vec   = Emb[:minilm]["hello"]            # use -> Array of Float
vecs  = Emb[:minilm]["hello", "world"]  # use -> Array of Array of Float
```

Embeddings are cached per thread, so reusing a lazy value (or creating an
identical pair again in the same scope) is free after the first use. A pair whose
embedding fails materializes as `nil`, matching `EMB.MULTI`'s per-pair null
behavior; siblings in the same batch still succeed.

#### The create-then-consume contract

Loaders only fire when a value is **used**. Create all loaders *first*, then
consume them, so they share one round trip:

```ruby
texts.each { |t| process(Emb[:minilm][t]) }   # wrong: one EMB per item
loaders = texts.map { |t| Emb[:minilm][t] }   # right: ONE EMB for all
loaders.each { |l| process(l) }
```

A loader that is created but never used **never embeds** (unless a sibling batch
fires first) and is silently dropped when the thread's scope ends. Duration and
scope: batching is per-thread — a multithreaded app issues one `EMB`/`EMB.MULTI` per
thread per flush.

### `lazy` configuration option

Setting `lazy: :multi` or `lazy: :batch` makes the standard proxy API defer, so
existing call sites batch automatically without restructuring:

```ruby
Emb.setup(url: "redis://localhost:6379", lazy: :multi)
# or
Emb.new(url: "redis://localhost:6379", lazy: :batch)
```

Under `lazy: :multi`, `Emb[:minilm]["hello"]` returns a lazy embedding that sends
`EMB` on first use (serial chunks; `EMB.MULTI` only for mixed-model scopes).
Under `lazy: :batch`, a resolving scope is split into one plain `EMB` per model plus
one share per deferred script call, and every share executes concurrently —
`EMB.MULTI` is never sent; with multiple `url`s the shares fan out across instances.
The default is eager (`lazy: false`). `Emb.multi` remains the explicit, eager,
deterministic composition API in every mode.

### Opt-in text packing

For a model whose embeddings are **byte-identical across batch compositions**,
you can opt into either or both optimizations. Both are off by default. Use
only verified model names on interchangeable replicas; a passing `EMB.INFO`
`batch_determinism` probe with zero tolerance is a useful check, not proof for
every input. Do not enable these settings for batch-dependent models.

```ruby
client = Emb.new(lazy: :multi, batch_size: 4, text_packing: {
  by_length: [:minilm],     # omit for deduplication alone
  deduplicate: [:minilm],   # omit for length packing alone
  max_texts: 512,
  max_command_bytes: 1_048_576
})

Emb::BatchScope.wrap do
  pending = texts.map { |text| client[:minilm][text] }
  pending.map(&:to_a)  # original input order
end
```

- `by_length` groups deferred calls by the byte length of their longest text
  when a single model and format span multiple commands. It keeps each call
  intact and uses the new grouping only if estimated padding drops without
  changing the command count. Under `:batch` this applies per model. **Wire
  order and which calls share a failure can change**; result order and
  failure isolation per command do not. Byte length only approximates tokens.
- `deduplicate` sends each distinct text once within a plain `EMB` command,
  including repeated texts in a single eager or deferred call such as
  `client[:minilm]["a", "b", "a"]` or `client[:minilm][texts]`. It returns all rows, independently
  mutable, in the requested order. It never merges separate commands.

Both work with binary and `format: :values` replies. Mixed-model `EMB.MULTI`,
explicit `client.multi` blocks, scripts and images are unchanged. The same
options can be set with `Emb.configure { |c| c.text_packing = ... }`; pass
`text_packing: nil` to disable them for one client.

The two positive limits are **required safety bounds**, not server settings.
Use values no higher than the smallest `max_texts` and `max_command_bytes`
accepted by any replica, including after runtime configuration changes (use a
finite bound for an unlimited server). The client does not query the server.
It skips optimization when an original or proposed command may exceed those
bounds or the client's `batch_size`, so oversized calls still reach the server
unchanged for normal truncation or rejection.

To measure each option separately, run `bundle exec ruby bench/text_packing.rb`
from `gems/emb` against an isolated, preloaded fp32 `minilm` on
`127.0.0.1:27531` with caching disabled, one worker, eight intra-op threads,
`max_length: 128` and batching enabled. The benchmark checks every vector
against the unoptimized public API in input order and reports paired wall
and server CPU measurements alongside unchanged-client controls.

### Clearing the cache per request

The per-thread batch scope holds cached embeddings for the life of the thread.
In a Rails application the bundled Railtie mounts `Emb::Middleware`
automatically, so the scope is cleared at the end of every request with no
configuration:

```ruby
# nothing to do — Emb::Railtie inserts Emb::Middleware for you
```

Opt out if you want to manage the stack yourself:

```ruby
# config/application.rb
config.emb.middleware = false
```

If your Gemfile loads `emb` before Rails is required (non-standard boot order), the
guarded railtie require in `emb.rb` is skipped — add `require "emb/railtie"` in
`config/application.rb` right after `require "rails/all"` (or in an initializer).

The middleware is also safe to mount manually in any Rack app. In a Rails app,
set the opt-out as well so the Railtie does not add a second copy:

```ruby
# config/application.rb
config.emb.middleware = false
```

```ruby
# wherever you build the stack
use Emb::Middleware
```

A duplicate mount is harmless — clearing the per-thread scope is idempotent — but
the opt-out keeps the stack clean and makes the intended wiring explicit.

The scope is cleared even when the app raises, and a fresh scope starts
automatically with the next request. Loaders created but never used within a
request are dropped — the create-then-consume contract applies per request.

### Job-scoped cache clearing

The Railtie also registers `Emb::JobMiddleware` — the same per-scope clearing
for background work — for every job framework present. Each job execution
starts with a fresh batch scope: cached embeddings and loaders created but
never used are dropped at the end of the job (even when it raises), so worker
threads never leak scope state between jobs.

- **ActiveJob** (SolidQueue, Sidekiq, Shoryuken, async, test adapters): an
  `around_perform` callback on `ActiveJob::Base` registered by the Railtie.
- **Plain Sidekiq workers** (non-ActiveJob): a server middleware added by the
  Railtie.
- **Plain Shoryuken workers** (non-ActiveJob): a server middleware added by the
  Railtie.

```ruby
# opt out of all job-scope protection
config.emb.job_middleware = false
```

In a non-Rails process, register the middleware manually:

```ruby
# sidekiq.rb / an initializer
Sidekiq.configure_server do |config|
  config.server_middleware { |chain| chain.add Emb::JobMiddleware }
end

# Shoryuken
Shoryuken.configure_server do |config|
  config.server_middleware { |chain| chain.add Emb::JobMiddleware }
end
```

The Railtie also registers `Emb::JobMiddleware` into the `Sidekiq::Testing` middleware
chain when `Sidekiq::Testing` is loaded *before the app finishes booting* (e.g. a dev
`INLINE_SIDEKIQ` initializer). For RSpec test modes, `sidekiq/testing` typically loads
after the app boots, so require it before your environment to get per-job clearing in
fake/inline tests — e.g. `gem "sidekiq", require: ["sidekiq", "sidekiq/testing"]`.

## Telemetry (OpenTelemetry)

Optional: the gem ships no OpenTelemetry dependency, and there is no emb setting.
Install the SDK and the client emits `emb.embed`, `emb.batch`, and `emb.share`
spans plus `emb.client.*` metrics — per-call latency, the `lazy` queue, batch
shape, and observed parallelism.

```ruby
gem "opentelemetry-sdk"
gem "opentelemetry-exporter-otlp"
```

[TELEMETRY.md](TELEMETRY.md) has the setup, the span and metric reference, and
Datadog queries. `OTEL_SDK_DISABLED=true` turns it off.

## Performance

### Eager-burst pipelining (no new API)

For a burst of independent eager calls (feelers across call sites, fan-ins where
batching doesn't fit), coalesce them into one packet with `RedisClient#pipelined`:

```ruby
client = Emb.new(url: "redis://localhost:6379")

a = client.pools.first.with do |conn|
  conn.pipelined do |pipe|
    texts.each { |t| pipe.call("EMB", "minilm", t) }
  end
end
# a -> Array of Float32-binary replies; unpack each with r.unpack("e*")
```

`Client#pools` exposes the per-instance pools' `RedisClient` connections (the
first pool for a single-instance client). This measurably beats
plain per-call round trips; use it for bursts, and `Emb.multi` or a deferred `lazy`
mode when you want
server-side coalescing into one packed inference.

### Benchmark harness coverage

The client benchmark harness (`gems/emb/bench/bench.rb`, `just bench-ruby`)
reports one row per execution mechanism: `eager` (one `EMB` per call), `multi`
(coalesced `EMB`, or `EMB.MULTI` for mixed models), `batch` (concurrent `EMB` chunk shares),
`pipelined` (raw RESP pipelining), and `threaded` (eager across threads).
`just bench-ruby-multi` starts two partitioned emb instances and adds the
url-array rows `eager-2node` (round-robin distribution) and `batch-2node`
(concurrent fan-out across instances); the two-node rows are skipped unless a
second instance is reachable (`EMB_BENCH_PORT2`).

### RESP driver: pure-Ruby default, `hiredis` on demand

The pure-Ruby RESP parser is the default. The C `hiredis` driver only meaningfully helps
the all-round-trip eager path (about +12% req/s) and is ~neutral for batched/pipelined
workloads, so it is not worth the native-build dependency by default. Enable it when
round-trip-heavy eager traffic dominates:

```ruby
require "hiredis-client"
Emb.setup(url: "redis://localhost:6379", driver: :hiredis)
```

### Horizontal scaling

emb instances are stateless — the model lives in memory and the LRU cache is per
instance. Scale out without a cluster client:

- **Model sharding** — run each instance with a subset of models; route by model via
  dedicated clients (`Emb.new(url: "redis://model-a:6379")`).
- **Text-keyed sharding** — several instances serving the same model behind an L4 /
  load balancer for same-model scale.
- **Cache warm-up** — because the cache is per instance, each new box starts cold
  (optionally seed with `-cache` and a warmup pass).

Lazy batching stays per server (a thread's loaders target one client), so batching and
horizontal scale compose: each instance receives one `EMB` (single model) or `EMB.MULTI` (mixed) share per request.

### Commands

```ruby
Emb.models   # => [{name: "minilm", dim: 384, status: "ready"}, ...]
Emb.info(:minilm)  # => {dim: 384, workers: 10, requests: 42, ...}
Emb.stats    # => server statistics hash
Emb.help     # => command reference string
Emb.ping     # => "PONG"
```

## Development

### Console

Start an IRB session with the gem loaded:

```bash
bundle exec rake console
```

### Lint

```bash
bundle exec rubocop
```

### Tests

Start the emb server, then run the test suite:

```bash
# From the repo root:
./bin/emb -config test-two-models.yaml &

# From gems/emb/:
bundle exec rake
```

The server contract (shipped as `lib/emb/commands.json`) has 22 commands:
`AUTH`, `CLIENT`, `CONFIG`, `EMB`, `EMB.CACHE.FLUSH`, `EMB.EVAL`, `EMB.EVSHA`,
`EMB.HELP`, `EMB.IMG`, `EMB.IMGMULTI`, `EMB.INFO`, `EMB.MODELS`, `EMB.MULTI`,
`EMB.READY`, `EMB.SAVE`, `EMB.SCRIPT`, `EMB.STATS`, `HELLO`, `INFO`, `MONITOR`,
`PING`, `SHUTDOWN`.

The suite covers the embedding path — `EMB`, `EMB.MULTI`, `EMB.MODELS`,
`EMB.INFO`, `EMB.HELP`, and `PING` — plus instance-based clients, URL
configuration, and connection pooling.

### Command contract

The gem ships the server's command contract as `lib/emb/commands.json`. `spec/emb_commands_contract_spec.rb`
fails when a command name or a keyword the gem sends is missing from that contract, and when the shipped copy
differs from the repository's `commands.json`. After a server contract change, regenerate the
repository catalog, then refresh the copy:

```bash
just commands-gen
bundle exec rake commands:sync
```

Those specs stub the connection, so they also run where no server exists:
`EMB_NO_SERVER=1 bundle exec rspec spec/emb_commands_contract_spec.rb`.
