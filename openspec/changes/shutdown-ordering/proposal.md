# Proposal

## Why

Shutdown can free native state under live work.

1. `Registry.ResolveReady` starts the lazy-load goroutine and the goroutine takes the registry read lock *inside* itself. `Close` (write lock) can therefore run first: it clears the registry and closes resources, then the load runs `ensurePool` and opens sessions after `DestroyEnvironment` — a crash plus a permanent leak of those sessions.
2. The boot warm goroutine is not part of the shutdown drain. `cmd/emb/main.go` discards `WarmScripts`' done channel, `Shutdown` waits only on `s.active`, and `reg.Close()` then closes tokenizer/session resources while a payload may be inside `RunNamed` — a use-after-free on teardown.

Both races only bite at shutdown, which is why neither request-path nor race-detector tests exercise them today.

## What Changes

- `ResolveReady` takes the registry read lock before spawning the load and the goroutine confirms the entry is still registered (registry not closed) before opening sessions.
- `warmScriptsAsync` joins the shutdown drain (`s.active`), and the warm loop stops between payloads once shutdown has begun, so an in-flight payload finishes inside the drain budget instead of racing `Close`.
- A test drives both overlaps deterministically: begin the lazy load / warm payload, begin shutdown, assert no session is opened after close and shutdown does not hang.

No user-visible command changes.

## Capabilities

### New Capabilities

None.

### Modified Capabilities

- `model-lifecycle`: a lazy load and registry close cannot overlap.
- `script-preload`: the boot warm participates in shutdown.

## Impact

`internal/registry/registry.go`, `internal/server/script.go`, `internal/server/shutdown.go` (if the drain needs an explicit hook); tests in `internal/registry` and `internal/server`.
