# Tasks

## 1. Client-visible errors stay opaque

- [x] 1.1 Map non-sentinel model-load failures in `writeModelError` to a stable reply and log the chain, and make `ModelEntry.Status` report `failed` without `loadErr` text; verify a reply and `EMB.MODELS` contain no `/` from the model path (`go test ./internal/server/ -run 'Model.*Error|Info.*Model'`)
- [x] 1.2 Omit `cache_snapshot_file` and `cache_restore_error` from pre-auth `INFO` while keeping them post-auth; verify both cases (`go test ./internal/server/ -run 'INFO|Config'`)

## 2. Absence is not failure

- [x] 2.1 Add an `hfhub` not-found sentinel for HTTP 404 and skip an optional sidecar only on that error; verify a fake 404 succeeds and a fake 503 fails the download (`go test ./internal/hfhub/`)
- [x] 2.2 Replace the `os.Stat` existence checks in `registry.downloadModel` and `hfhub.Download` with `errors.Is(err, fs.ErrNotExist)` and verify a permission error surfaces (test with a non-readable file)
- [x] 2.3 Keep the underlying read error in snapshot header parsing (`%w`) and verify `errors.Is(err, io.ErrUnexpectedEOF)` matches a short read (`go test ./internal/server/ -run 'Snapshot'`)

## 3. One readiness truth

- [x] 3.1 Delete `ModelEntry.loaded` and `Registry.ModelsLoaded`, update `snapshot_lifecycle_test.go` to read the published pool, and verify `go test ./internal/registry/` passes with `go vet ./internal/registry/`

## 4. Integration

- [x] 4.1 Run `go test ./internal/server/ ./internal/hfhub/ ./internal/registry/ -count=1` inside `nix develop` and verify no error-message or status test regressed
