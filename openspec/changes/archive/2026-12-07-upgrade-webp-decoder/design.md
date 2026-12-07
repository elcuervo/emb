# Design

## Context

See `proposal.md` for motivation. The relevant current state:

- `internal/imageproc/imageproc.go:23` blank-imports `golang.org/x/image/webp`; `Decode` at line 147 calls `image.Decode`, which routes lossless WebP chunks through `vp8l.Decode`.
- `go.mod` pins `golang.org/x/image v0.25.0`; repo `go 1.26.0`, Docker builder `golang:1.26-bookworm`, CI `go-version: "1.26"`.
- Upstream fixes the issue in v0.45.0 by rejecting a maximum Huffman group index at or above 2600 (`vp8l: too many Huffman trees`) and remapping referenced groups instead of allocating every declared index.
- The release workflow (`.github/workflows/release.yml`) is the only path that pushes the server image: multi-arch, tagged `<release tag without v>`, plus `latest` for a stable tag. CI's `release-images` job builds without pushing and only runs when `Dockerfile`, `dns/Dockerfile`, or `.github/versions.env` changes, so a `go.mod`-only diff does not exercise it. `just docker-push` is the manual equivalent.

## Goals / Non-Goals

**Goals:**
- Ship the patched decoder with the smallest dependency diff.
- Make "the deployed server runs the patched decoder" verifiable from build metadata and an image digest.
- Keep preprocessing output, caps, and the wire surface unchanged.

**Non-Goals:**
- Adding a crafted-VP8L fixture or a local memory-limit test; the fix is upstream and the payload is not in-repo.
- Changing `max_image_bytes`, adding a new config key, or adding automatic vulnerability scanning to CI.
- Replacing the WebP decoder or vendoring it.

## Decisions

**Pin v0.45.0, not the latest v0.48.0.** v0.45.0 is the first fixed release and requires Go 1.25.0 with x/sys v0.47.0 / x/text v0.41.0 — both below the versions already in `go.mod` (x/sys v0.48.0, x/text v0.42.0), so only the x/image lines move. v0.48.0 requires Go 1.26.0 and would force x/sys v0.50.0 and x/text v0.44.0, adding two unrelated bumps to a security fix. Alternative considered: `@latest`; rejected as wider blast radius for no benefit.

**No source change.** The vulnerable symbol is reachable only through the existing blank import; upgrading the module is the complete fix. Adding a wrapper or a custom decoder would duplicate upstream logic.

**Verify the version from build metadata, not from `-version`.** `emb -version` reports only `main.version`. `go version -m <binary>` prints the module list, including the `golang.org/x/image` dependency. The runtime image has no Go toolchain, so an image check extracts `/usr/local/bin/emb` and inspects that binary.

**Publish through the existing release path.** The image is rebuilt by the release workflow (or `just docker-push` when a deploy precedes the next tag); no new publish job is introduced. The digest is read from the registry after the push. Alternative considered: extending the CI `images` filter to include `go.mod`/`go.sum`; rejected because it would make every dependency change pay a 60-minute multi-arch build, and the release build already covers the artifact that ships.

**Specify the allocation bound in `image-embeddings`.** The existing memory-budget requirements size concurrency from header dimensions; the VP8L amplification bypasses both byte and pixel caps. A requirement phrased as behavior (refuse the crafted payload, do not allocate by declared count) keeps the guarantee with the capability instead of with a library version. Alternative considered: `request-size-guardrails`; rejected because that capability governs the pre-decode command/image budget, while this bound lives inside the decoder.

## Risks / Trade-offs

- **Valid lossless WebP with more than 2600 Huffman groups is now rejected** → libwebp's encoder emits at most 2600 groups, so encoder-produced files are unaffected; the patched decoder matches libwebp's ceiling. Acceptable.
- **No local regression test for the crafted payload** → the version pin plus the advisory's fixed range is the guard; the decoder behavior is covered by upstream tests. A locally generated PoC would add a large binary fixture for one already-fixed path.
- **The image digest is only meaningful if deployment consumes that tag or digest** → record the repository digest from `docker buildx imagetools inspect` and verify the running container's image ID/digest against it during deployment.
- **A `go.mod` change alone does not trigger CI's image build** → build the image explicitly as part of this change's verification instead of waiting for CI.

## Migration Plan

1. Merge the dependency bump and spec delta.
2. Run the host checks: module resolution, `go test ./internal/imageproc/ ./internal/server/`, golden preprocessing, and the vision embedding parity test with a downloaded model.
3. Build the server image from the merged revision and confirm its embedded binary reports `golang.org/x/image v0.45.0`.
4. Publish via the release workflow (or `just docker-push` for an immediate deploy), record the pushed manifest digest, and deploy by that digest/tag.
5. Rollback is redeploying the previous image digest; no data or schema migration is involved.
