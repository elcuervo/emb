# Proposal

## Why

The new troubleshooting text, the new startup errors, and `AGENTS.md` all tell a user to pass `-ort-lib <dir>`, but the value is handed to `dlopen` unchanged, so the documented remedy cannot work — the library path must be the file (the gem wrapper already passes a file). Separately, `libraryCandidates` probes bare sonames before the executable's directory, so a system ONNX Runtime wins over the tarball's bundled one, which contradicts the change's own risk mitigation ("prefer the co-located copy when present") and makes a release tarball non-deterministic on a host that happens to have ORT installed.

## What Changes

- `-ort-lib` accepts either the shared library file or a directory containing it; a directory is probed for the platform's candidate names.
- Runtime discovery prefers the executable's directory over the loader path, so an extracted tarball always uses its bundled runtime.
- The requirement names both behaviours, and the operations guide's probe-order sentence matches.

## Capabilities

### New Capabilities

None.

### Modified Capabilities

- `standalone-distribution`: `-ort-lib` accepts the directory the docs describe, and a co-located runtime precedes the loader path.

## Impact

`internal/onnx/runtime.go`, `internal/onnx/runtime_test.go`, `docs/operations.md`, `README.md`, `AGENTS.md`.
