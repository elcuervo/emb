# Proposal

## Why

Client-visible surfaces disclose host state and conflate failure with absence:

- A model-load failure reaches the client verbatim (`ERR creating session for "/srv/models/x" (external initializers folder "/srv/models")…`) and `EMB.MODELS` appends the same chain as `failed: …`; `writeModelError` forwards any non-`ErrNotReady` error.
- Pre-auth `INFO` (deliberately auth-exempt) prints `cache_snapshot_file` and `cache_restore_error`, leaking filesystem paths.
- Optional HuggingFace sidecars swallow every download error, so a 5xx/timeout on `tokenizer.json` is indistinguishable from a 404 and boot fails later with a misleading "no such file". The local `os.Stat` checks treat any error (EACCES/EIO) as "missing" and re-download over weights they could not read.
- `ModelEntry.loaded` is a second readiness flag that `Add` never sets, so `Registry.ModelsLoaded` disagrees with `Status`; it has no production caller (one test seam).

## What Changes

- One stable client error for model-load failure (`ERR model unavailable` or the matching existing sentinel); the detailed chain goes to the log. `EMB.MODELS` reports `failed` without the chain.
- Pre-auth `INFO` omits absolute paths (both fields); authenticated answers keep them.
- `hfhub` returns a not-found sentinel for HTTP 404; only that skips an optional sidecar, any other failure fails the model download. Local existence checks use `errors.Is(err, fs.ErrNotExist)` and surface other stat errors.
- Snapshot header reads keep the underlying read error with `%w` instead of reporting "unsupported version"/"invalid count" for a short read.
- Delete `loaded` and `ModelsLoaded()`; readiness is `LoadedPool() != nil`, matching `Status`.

## Capabilities

### New Capabilities

None.

### Modified Capabilities

- `command-contract`: client-visible errors do not disclose host state.
- `redis-style-info`: the pre-auth probe omits filesystem paths.
- `huggingface-model-download`: only a missing optional file is skipped.

## Impact

`internal/server/server.go`, `internal/server/info.go`, `internal/server/snapshot.go`, `internal/registry/registry.go`, `internal/hfhub/hfhub.go`; tests in those packages; `docs/configuration.md` if it quotes the old INFO fields.
