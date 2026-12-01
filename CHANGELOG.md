# Changelog

All notable changes to `emb` are documented here. The format follows
[Keep a Changelog](https://keepachangelog.com/en/1.1.0/). Releases are tagged
`vMAJOR.MINOR.PATCH`, with a `.preN` suffix for a prerelease. The client gem's
changelog is [gems/emb/CHANGELOG.md](gems/emb/CHANGELOG.md).

## [0.5.0.pre1] - 2026-11-30

### Added

- Release verification: each published tarball must execute and report its tag,
  a `SHA256SUMS` manifest is published, and the amd64 server must report the tag
  from `INFO`.
- `install.sh` verifies the checksum manifest before extraction and fails closed
  on a missing or mismatched one (`EMB_SKIP_VERIFY=1` opts out).

### Changed

- Docker images obtain ONNX Runtime from the official NuGet package, with the
  runtime and tokenizer versions sourced from `.github/versions.env`.
- Linux binaries resolve a co-located `libonnxruntime.so`, and the release build
  sets an `$ORIGIN` runpath, so an extracted tarball runs without loader setup.
- Missing-runtime startup errors name every probed path and the `-ort-lib`
  remedy.

### Fixed

- CI builds the server and DNS images when their inputs change, so a broken
  build fails a pull request instead of a release.
- The reference documentation lists every accepted configuration key, and a
  check fails when a key is added without a documented entry.
- A prerelease tag publishes its version image without moving `latest`, and
  gem publication compares exact versions, so a prerelease no longer masks the
  stable release.

## [0.4.3.pre6]

See the archived change history and `git log` for earlier releases.
