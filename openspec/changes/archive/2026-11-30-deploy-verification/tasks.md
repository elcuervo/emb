# Tasks

## 1. Report the live bridge state

- [x] 1.1 Add the running server version and each preset SHA1 to the bridge's read-only status surface, and verify with `curl` against `just website-dev`.
- [x] 1.2 Add a test that the status fields reflect the loaded presets, and verify it fails when a digest is changed.

## 2. Report the live DNS state

- [x] 2.1 Expose the DNS service version on its existing HTTP surface, and verify with `curl` against a local run.

## 3. Verify deployments

- [x] 3.1 Add `just deploy-check` that compares the live version and digests with the repository and exits non-zero on a mismatch, and verify it against a deliberately stale local bridge.
- [x] 3.2 Make the presets check compare against the live bridge, and verify a mismatch is reported.
- [x] 3.3 Distinguish unreachable from stale in the output, and verify both cases.

## 4. Document the flow

- [x] 4.1 Add the deploy-and-verify checklist to the operations docs, and verify each command runs.

## Workflow follow-up

- Archive the change after the sandbox and DNS have been redeployed and probed.
