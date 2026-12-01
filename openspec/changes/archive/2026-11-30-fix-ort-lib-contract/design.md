# Design

## Context

See proposal.md — Why. `InitEnvironment(libPath)` → `initEnvironment` calls `ort.SetSharedLibraryPath(libPath)` then initialises; `onnxruntime_go` passes that string to `dlopen`, whose contract is a file. `libraryCandidates(goos, exeDir)` returns the bare sonames first and the executable-directory paths last. `docs/operations.md`, `README.md`, `AGENTS.md` and the two startup errors all describe `-ort-lib <dir>`.

## Goals / Non-Goals

**Goals:**
- The remedy the docs and errors name actually loads the runtime.
- A tarball's bundled runtime is what runs, unless `-ort-lib` overrides it.
- One search order, still a pure function with table tests.

**Non-Goals:**
- Changing the tarball layout or adding `-rpath` handling.
- Searching `/usr/lib` style directories ourselves; `dlopen`'s loader path already covers those through the bare names.

## Decisions

- **Accept a directory or a file for `-ort-lib`.** `initEnvironment` stats the path: a directory is expanded to the platform's candidate names inside it (first that exists), a file is used as-is. The stat is injected like `setPath`/`init`, so the branch is tested without touching a real filesystem. Alternative: change every doc to require the file — the spec, the gem wrapper's sibling docs and three error strings all describe a directory, and a forgiving flag is the smaller total change.
- **Probe the executable directory before the bare sonames.** `libraryCandidates` emits `filepath.Join(exeDir, name)` first, then `name`. `-ort-lib` is unaffected because it bypasses the candidate list entirely, so "explicit wins" stays true. Alternative: keep loader-first and reword the design — but then a host with an older system ORT silently runs the tarball against a mismatched runtime, the exact failure the release smoke test exists to catch.
- **Keep the probe pure.** The reorder is a list-construction change, so both platforms' orders stay testable on any host.

## Risks / Trade-offs

- A dev build in `bin/` beside a stale `libonnxruntime.dylib` would now prefer it → `just build` does not copy the runtime, so `bin/` has none; a developer who put one there asked for it.
- A directory containing several candidate names picks the first that exists → the same order the loader path would have used.
- `-ort-lib` pointing at a directory with no candidate still fails → the error names the directory and the candidates tried.

## Migration Plan

No configuration change. A deployment that already passes a file continues to work; one that follows the docs for the first time now works.
