# Design

## Context

See `proposal.md` — Why. The root and DNS Dockerfiles fetch ONNX Runtime from a GitHub release path that now returns 404; `website/repl/Dockerfile` and CI already use the NuGet package. The runtime version is duplicated between `Dockerfile` ARG defaults and `.github/versions.env`.

## Goals / Non-Goals

**Goals:**
- One reproducible source and version for the image runtime.
- Both images built on every relevant pull request.
- Every published artifact executed once before the release completes.

**Non-Goals:**
- Changing the runtime version, image contents, or entrypoints.
- Publishing images from pull requests.

## Decisions

- **NuGet package as the runtime source.** It is the source the sandbox image and CI already use, and the only one that resolves today. Alternative: the GitHub release archive — rejected, 404 for the pinned versions.
- **`.github/versions.env` is the single version source.** Dockerfiles take the version as a build arg and default it to the same value, so a bare `docker build` still works and a release build cannot drift.
- **CI builds images on Dockerfile/input changes**, reusing the existing diff classifier. The job is path-filtered like `sandbox`, so an unrelated change does not pay for a multi-arch build.
- **Artifact smoke runs after packaging, before gem publication.** Extract the tarball in a temp directory, run `emb -version`, and assert the tag. A second check starts the binary against the minilm fixture and reads `INFO`.
- **Checksums are a release asset**, generated over every tarball. `install.sh` verifies with `shasum -a 256` (portable) and fails closed unless `EMB_SKIP_VERIFY=1`.

## Risks / Trade-offs

- NuGet availability or throttling → cache the package in the workflow and pin the version.
- arm64 emulation makes image builds slow → reuse buildx cache and keep the job path-filtered.
- Fail-closed checksums break installs from older releases → explicit opt-out and a clear error naming the release.

## Migration Plan

Land the Dockerfile change first (restores arm64 and Docker builds), then the CI job, then checksums. No rollback beyond reverting the workflow; images are rebuilt from the same source.
