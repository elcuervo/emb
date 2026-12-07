# Proposal

## Why

Lossless WebP decoding in `golang.org/x/image` v0.25.0 allocates a Huffman tree for every group index a crafted VP8L payload declares, so a ~12 MiB file can force more than 3 GiB of allocation (GO-2026-6222 / CVE-2026-46603, fixed in v0.45.0). `EMB.IMG`/`EMB.IMGMULTI` decode client-supplied bytes, making this a remote memory-exhaustion denial of service. The existing 32 MiB byte cap and decoded-pixel cap do not bound this allocation because it is neither payload-size-shaped nor dimension-shaped.

## What Changes

- Upgrade `golang.org/x/image` from v0.25.0 to v0.45.0, the minimum patched release, in `go.mod` and `go.sum`. v0.45.0 requires Go 1.25.0 and x/sys v0.47.0 / x/text v0.41.0, all already satisfied by the repo's Go 1.26.0 toolchain and current indirect versions, so no other dependency moves.
- Add an explicit image-decoding allocation bound to the `image-embeddings` capability, so the guarantee is specified rather than only inherited from a dependency version.
- Rebuild the server Docker image and record its digest. Keep the byte and pixel caps, preprocessing parameters, reply formats, and embedding tolerances unchanged.

Non-goals: lowering the default `max_image_bytes`, adding a local crafted-VP8L fixture, changing any config key, or altering preprocessing output.

## Capabilities

### New Capabilities

None.

### Modified Capabilities

- `image-embeddings`: adds a requirement that image decoding bounds allocation independently of declared dimensions, so crafted lossless WebP is refused instead of exhausting process memory.

## Impact

- **Dependencies**: `go.mod`, `go.sum` (`golang.org/x/image` only).
- **Code**: no source change; `internal/imageproc/imageproc.go` (blank import of `x/image/webp` and the `image.Decode` path) exercises the patched decoder.
- **Artifacts**: the server image must be rebuilt and its digest recorded; CI's release image job only rebuilds when a Dockerfile or `versions.env` changes, and only a release tag pushes the image.
- **Behavior**: crafted lossless WebP now fails with a decode error; valid WebP, JPEG, and PNG inputs and their tensors are unchanged.
- **No changes** to the wire protocol, configuration surface, or Ruby client.
