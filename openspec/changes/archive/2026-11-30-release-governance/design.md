# Design

## Context

See `proposal.md` — Why. Release uploads carry no notes, there is no root changelog, the gem changelog is stale, Docker metadata forces `latest`, `install.sh` reads `/releases/latest`, `gem push` is not idempotent, and `emb-server` ships no licence.

## Goals / Non-Goals

**Goals:**
- Every release has a narrative and a checksum manifest.
- A version bump updates the changelog that ships in the gem.
- Re-running a release is safe; a pre-release does not take the stable channel.

**Non-Goals:**
- Changing gem names, platforms, or launcher behaviour.
- Automating the changelog from commits.

## Decisions

- **Root `CHANGELOG.md` plus `generate_release_notes: true`.** Generated notes cover the asset uploads; the root file is the human summary. Alternative: hand-written body — rejected, it drifts.
- **`just version` edits `VERSION` and the top gem changelog entry.** One script owns both surfaces; the release workflow writes `VERSION` from the tag and must not leave the changelog behind.
- **Detect pre-release from the tag suffix** and set `prerelease: true`; skip the Docker `latest` tag for those builds. Alternative: a manual input — rejected, easy to forget.
- **Idempotent publication**: query RubyGems for the version and skip if present; add a `concurrency:` group so two runs cannot race.
- **Exercise the packaged launcher** by installing the built gem and starting it against the minilm fixture before `gem push`.
- **Ship `LICENSE`** by copying the repository licence into the gem payload.

## Risks / Trade-offs

- RubyGems API latency or rate limits → cache the version lookup and fail open only on a clear network error.
- Generated notes are noisy → keep the root changelog authoritative and link it from the release.
- A pre-release that never becomes stable leaves `latest` behind → document the promotion step.

## Migration Plan

Land the changelog and `just version` change first, then the workflow changes. The next release exercises the new path; the previous stable `latest` is untouched until a stable tag lands.
