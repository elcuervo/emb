# Proposal

## Why

The release pipeline cannot build two of its three platforms. `Dockerfile:5,21` and `dns/Dockerfile:16,27` download ONNX Runtime from `github.com/microsoft/onnxruntime/releases/download/...`; those URLs return **404** for v1.27.0 and v1.27.1 (verified). The arm64 tarball and the Docker image are both built from that Dockerfile, and the gem-publish jobs declare `needs: [docker]`, so a tag publishes only amd64 + darwin tarballs and no gems.

## What Changes

- Rewrite the ONNX Runtime download in the root and DNS Dockerfiles to use the official NuGet package, mirroring `website/repl/Dockerfile:20,30-37`, and source the version from `.github/versions.env` instead of a hardcoded default.
- Add CI coverage for both Dockerfiles so a dead or drifting download fails a pull request instead of a release.
- Add a post-build artifact smoke step to the release workflow: download each published tarball, run `emb -version`, start it against the minilm fixture, and assert `INFO` reports the tag.
- Publish a `SHA256SUMS` asset and verify it in `install.sh` before extraction.
- Pin the darwin ONNX Runtime source to the same version as `.github/versions.env` (today `release.yml:243` uses unpinned `brew install onnxruntime`).

## Capabilities

### New Capabilities

None.

### Modified Capabilities

- `docker-build`: the image build SHALL obtain ONNX Runtime from a source that exists and SHALL be exercised in CI for both architectures.
- `standalone-distribution`: published tarballs SHALL be smoke-tested after build and accompanied by checksums that `install.sh` verifies.

## Impact

- `Dockerfile`, `dns/Dockerfile`
- `.github/workflows/ci.yml`, `.github/workflows/release.yml`
- `install.sh`, `justfile` (`docker`, `docker-push`, `dns-image`, `dns-deploy`)
- No server API or wire-format change.
