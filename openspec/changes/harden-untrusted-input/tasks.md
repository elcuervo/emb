# Tasks

## 1. Reply conversion depth

- [x] 1.1 Add a 200-level depth guard to `convertValue`/`EncodeReply` in `internal/script/convert.go` and verify `TestEncodeReplyCyclicTableIsRejected` and the existing conversion tests pass with `go test ./internal/script/ -run 'Reply|Convert'`
- [x] 1.2 Add the same depth guard to `luaValueToAny` (`json.encode`) in `internal/script/host.go` and verify the forbidden/cyclic cases return an error with `go test ./internal/script/ -run 'JSON'`
- [x] 1.3 State the reply depth bound in `docs/scripting.md` and verify the doc names the same 200 limit as the constant

## 2. Image decode memory bound

- [x] 2.1 Add `imageWorkers(largestPixels, budget int64, images int) int` (floor 1, `GOMAXPROCS` cap) and table-test the measured cases: 2 MP on 10 CPUs stays 10, 33.5 MP on 10 CPUs drops to 3, one cap-sized image runs at 1
- [x] 2.2 In `embedImages`, run one `imageproc.DecodeConfig` pass over the chunk (a header error fails only its slot), compute `budget = min(96 MiB × registry.EffectiveNumCPU(), registry.EffectiveMemoryLimit()/4)`, and size the existing semaphore; verify `go test ./internal/server/ -run 'IMG|Image'`
- [x] 2.3 Add a throughput-parity test: 2 MP and VGA chunks keep the pre-change worker count on the test host, and a 33.5 MP chunk gets a lower one (`go test ./internal/server/ -run 'Image.*Workers'`)

## 3. Cap changes are gated

- [x] 3.1 Apply `persistenceControlAllowed()` to the `max_command_bytes`, `max_image_pixels`, `max_images`, `max_texts`, and `max_pairs` setters and verify exposed/unauthenticated is refused while loopback and authenticated succeed (`go test ./internal/server/ -run 'Config'`)
- [x] 3.2 Extend the persistence-gate paragraph in `docs/configuration.md` to name the request caps and verify it lists all five

## 4. Integration

- [x] 4.1 Run `go test ./internal/script/ ./internal/server/ -count=1` inside `nix develop` and verify no existing conversion, image, or config test regressed
