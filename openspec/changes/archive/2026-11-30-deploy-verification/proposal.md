# Proposal

## Why

The sandbox bridge and the DNS service are deployed by hand (`justfile:1278`, `justfile:1233`), while only the static site auto-deploys from `main`. The site stamps `v0.5.0.pre1` and shows sandbox commands, but `cli.emb.is`/`dns.emb.is` can still run the previous server and older preset digests. `website-presets-check` compares the repository to itself, never to the live bridge, so drift is invisible until a visitor hits it. DNS cannot be redeployed at all until the release-artifact fix lands.

## What Changes

- Add a post-deploy live probe for the sandbox bridge and the DNS service: report the running server version and the preset SHA1s, and fail when they do not match the repository.
- Make the deploy step repeatable and documented, with the probe as its verification (automated where credentials allow, a checked list otherwise).
- Have `website-presets-check` (or a companion target) compare against the live bridge, not only the local tree.
- Require a sandbox + DNS redeploy after a server release, and record the deployed revision.

## Capabilities

### New Capabilities

None.

### Modified Capabilities

- `site-deployment`: a deployment SHALL be verifiable against the live service, not only against the repository.
- `sandbox-service`: the live bridge SHALL report the version and preset digests it is actually running.
- `dns-service`: a redeploy SHALL be verifiable by the same live probe.

## Impact

- `justfile` (`sandbox-deploy`, `dns-deploy`, `website-presets-check`)
- `website/repl/*`, `cmd/emb-dns` (version/digest surface if missing)
- `scripts/*`, `.github/workflows/*`
- No protocol change; adds an observability/verification surface.
