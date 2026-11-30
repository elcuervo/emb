# Tasks

## 1. Expected digests from the sandbox config

- [x] 1.1 Replace `local_presets()`'s directory glob with a parse of `website/repl/sandbox.yaml`'s per-model `scripts:` entries; verify the expected set equals the 10 preloaded presets on this tree and excludes `clap_audio.lua`, `clap_text.lua`, `xclip_text.lua`, `xclip_video.lua`.
- [x] 1.2 Add a check that every expected path exists in `website/repl/presets/`, so a config entry with no file fails the check; verify by pointing one entry at a missing file and observing the failure.

## 2. Exit codes

- [x] 2.1 Return 2 for a non-JSON bridge status, a status without `presets`, and a DNS body that is not a version; verify each branch with a stubbed `fetch`.
- [x] 2.2 Update `docs/operations.md`'s release-verification section to state exit 2 means "not the service" and exit 1 means "stale, redeploy"; verify the text matches the script's actual codes.

## 3. Bound the status probe

- [x] 3.1 Add the limiter charge and a non-blocking, short-deadline round trip to `Bridge.handleStatus`; verify a test where the upstream connection is held makes `/api/status` answer busy immediately, and an idle bridge still returns the version.
- [x] 3.2 Add the per-client rate case to `bridge_test.go`; verify a burst of `/api/status` requests is refused for the cooling period while `/api/exec` is unaffected.

## 4. Integration

- [x] 4.1 Run `just deploy-check` against the local `just website-dev` bridge and verify it exits 0 after the bridge serves the config's presets; then add one preset to the config without deploying and verify exit 1 naming it.
