# Tasks

## 1. Restore the image runtime source

- [x] 1.1 Switch the root `Dockerfile` ONNX Runtime download to the NuGet package used by the sandbox image, and verify `docker buildx build --platform linux/amd64 --output type=local,dest=/tmp/emb-img .` succeeds with `libonnxruntime.so*` present.
- [x] 1.2 Apply the same source to `dns/Dockerfile` and verify `just dns-image` builds.
- [x] 1.3 Source the runtime and tokenizer versions from `.github/versions.env` in both Dockerfiles, and verify a build with a mismatched `--build-arg` fails naming both versions.

## 2. Exercise image builds in CI

- [x] 2.1 Add a path-filtered CI job that builds the server image and the DNS image for both published architectures, and verify it runs on a Dockerfile-touching pull request and skips cleanly otherwise.

## 3. Verify published artifacts

- [x] 3.1 Add a release step that downloads each tarball, extracts it, runs `emb -version`, and asserts the tag; verify it fails when the version is deliberately mismatched.
- [x] 3.2 Publish a `SHA256SUMS` asset and verify `install.sh` aborts on a tampered tarball and succeeds on the real one.
- [x] 3.3 Add a release step that starts the extracted binary against the minilm fixture and asserts `INFO` reports the tag; verify with a `workflow_dispatch` dry run.

## 4. Document and verify the flow

- [x] 4.1 Document the checksum verification and its `EMB_SKIP_VERIFY` opt-out in `README.md`, and verify the documented commands run.
- [x] 4.2 Update `docs/operations.md` with the release verification steps, and verify the commands match the workflow.

## Workflow follow-up

- Archive the change after the release workflow has run once end to end.
