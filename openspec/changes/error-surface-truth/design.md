# Design

## Context

See `proposal.md` — Why. Constraints: `writeModelError` currently forwards any non-`ErrNotReady` error; `ModelEntry.Status` builds `"failed: "+loadErr`; `INFO` runs before auth; `hfhub.Download` returns untyped `fmt.Errorf` values; `ModelEntry.loaded` has one test consumer.

## Goals / Non-Goals

**Goals:** every client-visible message is stable and path-free; absence and failure stay distinguishable.

**Non-Goals:** changing the log format, or adding a structured error type hierarchy.

## Decisions

**Allowlist at the RESP boundary, not path scrubbing.** `writeModelError` keeps the existing sentinels (`ErrNotReady`, admission errors) and maps everything else to `ERR model unavailable`, logging the chain. Scrubbing strings with a path filter would miss ORT text and rot as messages change. `Status` returns `failed` for the same reason.

**One not-found sentinel in `hfhub`.** `Download` returns `ErrNotFound` for HTTP 404; the optional-sidecar loop skips only `errors.Is(err, ErrNotFound)` and returns any other error. Local checks use `errors.Is(err, fs.ErrNotExist)`. This uses the stdlib/error-chain convention already used across the repo.

**Delete `loaded` rather than set it in `Add`.** `LoadedPool() != nil` is already what requests and `Status` trust; the second flag only creates divergence. Deletion is smaller than making `Add` maintain it, and the one test consumer moves to the published pool.

**Pre-auth `INFO` omits the two path fields; post-auth keeps them.** The connection's auth state already exists for the auth gate, so this is a conditional on the existing state, not new tracking.

## Risks / Trade-offs

- [Operators lose the failure reason in `EMB.MODELS`] → it is logged at load time; the per-model status still distinguishes `failed` from `loading`.
- [Clients matching the old error text break] → only model-load failures change, and those were undocumented internals; tests assert the new stable text.

## Migration Plan

Documented error text changes for model-load failures. No config or data migration.
