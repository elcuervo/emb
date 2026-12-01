# Tasks

## 1. Make Linux discovery work

- [x] 1.1 Add Linux executable-directory candidates to `libraryCandidates` and verify with a table test for both `darwin` and `linux`.
- [x] 1.2 Update `internal/onnx/runtime_test.go` to expect the co-located Linux path, and verify `go test ./internal/onnx/` passes.
- [x] 1.3 Set `-rpath '$ORIGIN'` in the Linux release build and verify `readelf -d emb` shows the `$ORIGIN` runpath on the built artifact.

## 2. Prove the tarball works

- [x] 2.1 Add a release smoke step that extracts a Linux tarball into an empty directory and runs `./emb -version` without `LD_LIBRARY_PATH`; verify it fails when the runtime is removed from the tarball.
- [x] 2.2 Add a test for a symlinked binary resolving the real executable directory, and verify it passes.

## 3. Document the fallbacks

- [x] 3.1 Document `-ort-lib` and `LD_LIBRARY_PATH` in the install and operations docs, and verify the documented command resolves the runtime.
- [x] 3.2 Add the missing-runtime error text to the troubleshooting section, and verify it names the searched locations.

## Workflow follow-up

- Archive the change after a Linux tarball install is verified on a clean host.
