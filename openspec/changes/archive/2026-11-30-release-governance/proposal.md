# Proposal

## Why

A tag publishes artifacts without any release narrative: the three `softprops/action-gh-release` steps set neither `generate_release_notes` nor `body`, and there is no root `CHANGELOG.md`. The shipped gem changelog is stale at `0.4.3.pre4` while `VERSION` is `0.5.0.pre1` (`gems/emb/CHANGELOG.md:6`), and `just version` never bumps it. Prerelease policy is contradictory: uploads set `make_latest: false` but Docker metadata forcibly tags `latest`, while `install.sh` reads `/releases/latest`. The `emb-server` gem ships no `LICENSE`, its launchers are never installed or run before publication, and `gem push` is not idempotent.

## What Changes

- Add a root `CHANGELOG.md` and enable generated release notes (or an explicit body) on every release asset upload.
- Make `just version` update `gems/emb/CHANGELOG.md` alongside `VERSION`, and bring the current entry to `0.5.0.pre1`.
- Define prerelease semantics: mark pre-releases as such and stop overwriting Docker `latest` for them, or document the lag intentionally; make `install.sh` resolve the newest non-prerelease.
- Add a `concurrency:` group to the release workflow and make `gem push` skip an already-published version.
- Ship `LICENSE` in `gems/emb-server`, add `aarch64-linux` to both lockfiles, and install-and-run the gem launchers in release CI.
- Gate gem lint (`bundle exec rubocop`) in CI.

## Capabilities

### New Capabilities

None.

### Modified Capabilities

- `project-versioning`: a version bump SHALL update every user-visible version surface, including the gem changelog.
- `gems-release-lifecycle`: release publication SHALL be idempotent, SHALL mark pre-releases, and SHALL exercise the packaged launchers before pushing.

## Impact

- `justfile` (`version`, `release`, `validate-gems`)
- `.github/workflows/release.yml`, `.github/workflows/ci.yml`
- `CHANGELOG.md` (new), `gems/emb/CHANGELOG.md`, `gems/emb-server/*`
- `install.sh`
- No server runtime change.
