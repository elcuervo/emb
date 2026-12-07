# Tasks

## 1. Dependency upgrade

- [x] 1.1 Bump `golang.org/x/image` to v0.45.0 (`go get golang.org/x/image@v0.45.0 && go mod tidy`) and verify `go list -m golang.org/x/image` prints `v0.45.0` and `git diff go.mod` shows no other module version changed.

## 2. Host verification

- [x] 2.1 Run `go test ./internal/imageproc/ ./internal/server/ -count=1` and verify all tests pass, including the WebP, JPEG, and PNG decode fixtures.
- [x] 2.2 Run `go test ./internal/imageproc/ -run 'TestGolden' -count=1 -v` and verify both CLIP and SigLIP golden tensors stay within the existing 0.05 per-element tolerance.
- [x] 2.3 Run `go test ./internal/imageproc/ -run 'TestByteCap|TestPixelCap' -count=1` and `go test ./internal/server/ -run 'TestImageCaps' -count=1` and verify byte and pixel limits still reject over-limit inputs.
- [x] 2.4 With the vision model available (`just download-vision-model` if needed) and ONNX Runtime on the library path, run `go test ./internal/registry/ -run 'TestSigLIP2Vision' -count=1 -v` and verify the embedding parity test does not skip and reports cosine >= 0.999 with max|diff| <= 0.15.
- [x] 2.5 Run `just build` and verify `go version -m bin/emb | grep 'golang.org/x/image'` shows `v0.45.0`; also run `just lint` and verify it passes.

## 3. Server image rebuild

- [x] 3.1 Build the server image from the merged tree (`just docker` or `docker buildx build --load -t emb-webp-check .`), extract `/usr/local/bin/emb` with `docker create`/`docker cp`, and verify `go version -m` on the extracted binary reports `golang.org/x/image v0.45.0`.

## Workflow follow-up

- Archive this change once the release image is published and the digest is recorded.
- If a future dependency-only change must be proven in CI before release, consider adding `go.mod`/`go.sum` to the CI `images` path filter; this change deliberately does not.
