# Proposal

## Why

A connected client can terminate or exhaust the process with a few bytes. A cyclic Lua table returned from `EMB.EVAL` (`local t={} t[1]=t return t`) recurses in Go inside `EncodeReply` — outside gopher-lua's `PCall` — so the stack overflow is fatal and no `recover` runs. A ~2 KB PNG that declares 8000×4000 makes every decode worker allocate ~256 MB, and the worker count is `GOMAXPROCS`, so a 64-image chunk can transiently ask for gigabytes. The same client, on the documented default `:6379` listener with no password, can also clear every request cap with `CONFIG SET … 0`.

## What Changes

- **Reply conversion depth**: bound Lua nesting at 200 levels (gopher-lua's own call-stack limit) in RESP reply conversion and `json.encode`. A deeper or cyclic value returns an error instead of recursing.
- **Image decode memory**: bound decoded-pixel memory in flight per command. The worker count is sized from the largest *declared* image in the chunk (header-only `DecodeConfig`, measured at 1.2 µs) against a budget of 96 MiB per effective CPU, itself capped at a quarter of the process memory limit. Images up to 12 MP keep today's CPU-derived concurrency; only larger ones are throttled.
- **Cap changes are gated**: `CONFIG SET` for `max_command_bytes`, `max_image_pixels`, `max_texts`, `max_pairs`, and `max_images` reuses the existing auth-or-loopback gate (`persistenceControlAllowed`), so an exposed unauthenticated listener cannot disable its own guards. `0 = unlimited` remains available to authenticated or loopback clients.

Non-goals: changing the documented default `:6379` listener, a memory ceiling for Lua allocations, and decode timeouts.

## Capabilities

### New Capabilities

None.

### Modified Capabilities

- `script-eval`: reply conversion gains a depth bound.
- `image-embeddings`: concurrent decoding gains a memory bound.
- `redis-config-command`: request-cap changes gain the existing auth-or-loopback gate.

## Impact

`internal/script/convert.go`, `internal/script/host.go`, `internal/server/image.go`, `internal/server/config.go`; tests in `internal/script`, `internal/server`; `docs/configuration.md` (cap gating) and `docs/scripting.md` (depth bound).
