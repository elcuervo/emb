# Proposal

## Why

A tag in this project's own prerelease form (`v0.5.0.pre1`) produces no Docker image tag: semver cannot parse `0.5.0.pre1`, and the prerelease gate now removes `latest`, so the `docker` job pushes an empty tag set, fails, and both gem jobs — which depend on it — never publish. Separately, the new idempotent gem check matches an already-published prerelease of the same version, so the next stable push (`0.5.0` after `0.5.0.pre1`) is silently reported as already published.

## What Changes

- The Docker metadata block derives the version tag from the tag name itself, so a prerelease tag still pushes an image; `latest` stays stable-only.
- The workflow fails before pushing when tag derivation produces nothing, instead of failing inside buildx.
- The gem publication check compares exact published versions, so a prerelease no longer masks its stable release.
- Gem publication depends on `verify-artifacts`, so an artifact that fails its published smoke test blocks the gems.
- The release-verification example in the operations guide uses the tag being released.

## Capabilities

### Modified Capabilities

- `docker-build`: every release tag produces at least one image tag; a prerelease tag never produces `latest`.
- `gems-release-lifecycle`: idempotent publication matches the exact version, and a prerelease does not suppress the stable version.
- `standalone-distribution`: artifact smoke tests are a prerequisite of gem publication, not a parallel job.

## Impact

`.github/workflows/release.yml` (metadata tags, an empty-tag guard, the gem jobs' `needs`), `docs/operations.md` (release example), `CHANGELOG.md` (anchor).
