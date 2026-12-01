# Tasks

## 1. Lazy load cannot outlive the registry

- [x] 1.1 In `Registry.ResolveReady`, take the read lock before spawning the load and have the goroutine confirm the entry is still registered before `startLoad`; verify with a test that blocks the session factory, closes the registry, and asserts no session is opened after close
- [x] 1.2 Verify the existing lazy-load and status tests still pass with `go test ./internal/registry/ -run 'Lazy|Resolve|Status'`

## 2. The warm participates in the drain

- [x] 2.1 Register `warmScriptsAsync` in `s.active` and stop the warm loop between payloads when `s.shuttingDown` is set; verify with a test that begins shutdown during a gated payload and asserts the drain waits for it
- [x] 2.2 Verify a shutdown between payloads skips the remaining ones (`go test ./internal/server/ -run 'Warm'`)

## 3. Integration

- [x] 3.1 Run `go test ./internal/registry/ ./internal/server/ -count=1` and `go test -race ./internal/registry/ ./internal/server/ -run 'Shutdown|Warm|Resolve'` inside `nix develop`, verifying no shutdown test hangs or reports a race
