# Proposal

## Why

The documented Linux install path produces a binary that cannot load ONNX Runtime. `install.sh:27` extracts `libonnxruntime.so*` into `/usr/local/bin`, but `internal/onnx/runtime.go:244-254` only probes the executable directory on `darwin`; the release build (`release.yml:128-135`) sets no `-rpath`, unlike the Dockerfile (`Dockerfile:54`, `$ORIGIN`). `dlopen("libonnxruntime.so")` does not search the executable directory, so a tarball install fails at ORT init. Neither `-ort-lib` nor `LD_LIBRARY_PATH` is documented.

## What Changes

- Make Linux binary loading resolve a co-located `libonnxruntime.so*`, either by probing the executable directory on Linux as macOS already does, or by linking release binaries with `-rpath '$ORIGIN'`; pick one and apply it consistently.
- Update `internal/onnx/runtime_test.go:123`, which currently enshrines "linux ignores the executable directory".
- Document `-ort-lib` and `LD_LIBRARY_PATH` as explicit fallbacks in the install and operations docs.
- Add a release smoke test that extracts a Linux tarball into an empty directory and runs `./emb -version` and one `EMB` request without any system-installed ORT.

## Capabilities

### New Capabilities

None.

### Modified Capabilities

- `standalone-distribution`: a Linux tarball extracted to an empty directory SHALL run without additional libraries, matching the existing macOS `@loader_path` requirement.

## Impact

- `internal/onnx/runtime.go`, `internal/onnx/runtime_test.go`
- `.github/workflows/release.yml` (rpath, smoke step)
- `install.sh`, `README.md`, `docs/operations.md`, `docs/configuration.md`
- No wire-format change; only library discovery and install documentation.
