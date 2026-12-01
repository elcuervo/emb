# Design

## Context

See `proposal.md` — Why. The sandbox bridge and DNS service are deployed by hand; the site auto-deploys from `main`. The site can advertise a version and preset digests that the live bridge is not running, and `website-presets-check` compares the repository to itself.

## Goals / Non-Goals

**Goals:**
- A deployment is verified against what the live service answers.
- A stale bridge or DNS deployment is detected before a visitor sees it.
- The check is usable by a human and by CI.

**Non-Goals:**
- Fully automating the deploy credentials in CI.
- Changing the sandbox protocol or the DNS grammar.

## Decisions

- **Expose version and preset digests on the bridge's existing read-only status surface.** The bridge already serves `/stats`; add the running server version and each preset's SHA1 there. Alternative: a new endpoint — rejected, the surface exists.
- **Add a `just deploy-check` probe** that fetches the live status, compares version and digests with the repository, and exits non-zero on a mismatch. CI can run it on a schedule, not on every pull request.
- **Expose the DNS service's version** through its existing HTTP surface and probe it the same way.
- **Make the deploy step repeatable and documented**, with the probe as its completion check; credentials remain a human step where CI cannot hold them.
- **Compare against the live bridge, not the repository**, in the presets check.

## Risks / Trade-offs

- A public version string reveals the deployed revision → already visible in the site and logs; keep it to version and digests, no secrets.
- Network flakiness makes the probe noisy → run it after a deploy and on a schedule, with a retry and a clear failure message.
- A bridge that is down fails the probe → distinguish "unreachable" from "stale" in the output.

## Migration Plan

Land the status fields, then the probe, then make the deploy checklist require it. No protocol change; old bridges simply lack the fields until redeployed.
