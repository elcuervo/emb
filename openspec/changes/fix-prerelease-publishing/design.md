# Design

## Context

See proposal.md — Why. The release workflow derives the image tag with `docker/metadata-action` `type=semver,pattern={{version}}`. Node-semver rejects `0.5.0.pre1` even in loose mode (`\d+\.\d+\.\d+(?:-?id)?` — the `.` before `pre1` cannot match), so the entry yields nothing; `type=raw,value=latest` used to mask that for prereleases. Both gem jobs declare `needs: [docker]`; `verify-artifacts` is a sibling of `docker`, so its failure cannot block them.

## Goals / Non-Goals

**Goals:**
- A `.pre` tag publishes an image and both gems.
- Stable tags keep their existing image names (`0.5.0`, `latest`).
- Gem publication follows artifact verification.

**Non-Goals:**
- Renaming the project's tag or version convention.
- Publishing a rolling prerelease channel; prereleases remain opt-in by tag.

## Decisions

- **Derive the version tag with `type=match,pattern=v(.*),group=1` instead of semver.** `match` operates on the tag name, so `v0.5.0.pre1` yields `0.5.0.pre1` and `v0.5.0` yields `0.5.0`. `match` also sets `version.latest` whenever the ref is a tag, so the metadata block must set `flavor: latest=false` and re-add `latest` as an explicit, `PRERELEASE`-gated `type=raw` entry — otherwise a prerelease would still take `latest` through the flavor's default `latest=auto`. Alternatives: `type=raw,value=${{ env.EMB_VERSION }}` depends on the `env` context seeing a `$GITHUB_ENV` write from an earlier step (fragile), and normalising `VERSION` to true semver (`0.5.0-pre1`) would break every existing tag and the `install.sh` asset names.
- **Guard the derived tag set explicitly.** A shell check on `steps.meta.outputs.tags` fails with the tag name before buildx, so an unparsable future tag fails legibly instead of as "tag is needed when pushing to registry".
- **Compare exact gem versions.** `gem list -r <gem> --exact --all` prints `name (v1, v2, …)`; the check splits the parenthesised list on `, ` and requires an exact token, so `0.5.0.pre1` cannot satisfy `0.5.0`.
- **Make `verify-artifacts` a prerequisite of both gem jobs.** `needs: [docker, verify-artifacts]` keeps the image in the chain and adds the artifact gate. Verification already runs only outside `workflow_dispatch`; the gem jobs inherit that condition today through `docker`'s, so the new edge must not make them run on dispatch.

## Risks / Trade-offs

- A future tag shape that `match` cannot capture (no leading `v`) → the empty-tag guard fails the release with the tag named.
- The gem jobs now wait for verification, lengthening a release by the verification job's duration → accepted; the artifact gate is the point.
- `verify-artifacts` is skipped on `workflow_dispatch` while the gem jobs are not → the `needs` edge must preserve the jobs' existing condition; covered by task 3.2's inspection of the rendered workflow.

## Migration Plan

Ship with the next tag. No rollback needed beyond reverting the workflow; already-published gems and images are unaffected.
