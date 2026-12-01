# Design

## Context

See `proposal.md` — Why. macOS binaries use `@loader_path` and `libraryCandidates` probes the executable directory only on darwin. Linux candidates are bare sonames, the release build sets no rpath, and `install.sh` extracts the runtime beside the binary. `internal/onnx/runtime_test.go` currently asserts that Linux ignores the executable directory.

## Goals / Non-Goals

**Goals:**
- A Linux tarball extracted anywhere runs without loader configuration.
- Explicit `-ort-lib` and `LD_LIBRARY_PATH` remain supported and documented.

**Non-Goals:**
- Static linking of ONNX Runtime.
- Changing the tarball layout or runtime version.

## Decisions

- **Probe the executable directory on Linux too.** `libraryCandidates` is pure and already testable for both platforms; adding Linux `exeDir` candidates is the smallest change and makes the tarball layout work. Alternative: rely on `-rpath '$ORIGIN'` — also set it in the release build, but probing is what makes the pure function correct and testable without ELF inspection.
- **`-ort-lib` keeps precedence.** The explicit flag is the escape hatch for system installs; co-located discovery is a fallback, not an override.
- **Update the test that enshrines the old behaviour** rather than adding a parallel test; the contract changed.
- **Add a release smoke test** that extracts a tarball into an empty directory and runs `emb -version` plus one `EMB` request, so a loader regression fails the release, not the user.

## Risks / Trade-offs

- `dlopen` on a co-located path uses an absolute path, so symlinked binaries must resolve the real executable directory → use the resolved path, and test a symlinked invocation.
- A system runtime with an incompatible version could be picked up first on some hosts → document `-ort-lib` and prefer the co-located copy when present.
- Two mechanisms (probe + rpath) could disagree → probe order is explicit and tested.

## Migration Plan

Ship with the next release; existing tarballs are unaffected. Users who installed the runtime system-wide keep working through the loader path.
