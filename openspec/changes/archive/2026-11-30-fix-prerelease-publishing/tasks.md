# Tasks

## 1. Image tag derivation

- [x] 1.1 Replace `type=semver,pattern={{version}}` with `type=match,pattern=v(.*),group=1`, set `flavor.latest=false`, and keep the explicit `latest` entry gated on `PRERELEASE`; verify the derivation against `v0.5.0.pre1`, `v0.5.0`, and `v0.4.3.pre6`.
- [x] 1.2 Add the empty-tag guard that compares `steps.meta.outputs.tags` to `""` and fails naming `TAG_NAME`; verify the step exits non-zero when run locally with an empty value and passes with `0.5.0.pre1`.

## 2. Gem publication

- [x] 2.1 Replace both `grep -qw "$VERSION"` checks with an exact comparison over the split version list; verify with a shell stub whose output is `emb (0.5.0.pre1, 0.4.3)` for `VERSION=0.5.0` (must push) and `VERSION=0.5.0.pre1` (must skip).
- [x] 2.2 Add `verify-artifacts` to `needs` of `release-emb` and `release-emb-server`; verify the rendered job graph keeps both jobs off `workflow_dispatch` and still after `docker`.

## 3. Release documentation

- [x] 3.1 Rewrite the release-verification example in `docs/operations.md` to use `v0.5.0.pre1`, `emb_0.5.0.pre1_linux_amd64.tar.gz`, and the printed version `0.5.0.pre1`; verify every command in the example matches `release.yml`'s asset naming.
- [x] 3.2 Re-anchor `CHANGELOG.md`'s previous-release link at the newest tag (`v0.4.3.pre6`) and state the `.pre` tag convention instead of claiming plain semantic versioning; verify `git tag --sort=-v:refname | head -1` matches the anchor.

## Workflow follow-up

- After the first `.pre` tag runs, confirm the image tag exists, `latest` did not move, and both gems published.
