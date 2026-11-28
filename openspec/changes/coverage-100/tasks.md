# Tasks

## 1. Baseline and gate mechanics

- [x] 1.1 Record the fixture-complete baseline: with `just download-model` and the DINOv3 exports including their `.onnx_data` sidecars present, run `bash scripts/coverage.sh report` and save per-package totals plus the uncovered-block list to `openspec/changes/coverage-100/validation.md`. Verify: registry/server read above this host's partial-tree numbers, no test fails, and the saved list matches the change's task breakdown.
- [x] 1.2 Change `scripts/coverage.sh` to fail on `cov != tot` per package instead of comparing the rounded percentage, print each failing package's uncovered `file:start,end` blocks, and skip profile rows listed in `coverage-exclusions.txt`. Verify: `bash scripts/coverage.sh gate` fails and names a deliberately uncovered block, and a stale or non-`main` exclusion entry makes it fail.
- [x] 1.3 Add `scripts/coverage-selftest.sh` (plant an uncovered block in a temp copy of a package, assert the gate fails and names it; restore) and wire it as `just coverage-selftest`; verify the recipe passes on the clean tree and fails when the gate's block check is disabled.
- [x] 1.4 Update `coverage-floors.txt` header and `docs/testing.md` to state the 100% block-equality policy, the single `main_entry.go` exclusion, and how to run the selftest. Verify: the documented commands run as written.

## 2. Testable boundaries

- [x] 2.1 In `internal/onnx`, extract `libraryCandidates(goos, exeDir)` and `initFirst(candidates, init)`, make `InitEnvironment` delegate, and table-test darwin/linux candidate lists, the exe-directory fallback, first-success, and all-fail. Verify: `go test ./internal/onnx/` passes and `go tool cover -func` reports 100% for `runtime.go`.
- [x] 2.2 In `internal/server`, make the `New` cache-config failure reachable without exiting (package-level `fatalf` seam or an error-returning constructor), keeping the 82 existing call sites working. Verify: a test asserts the failure message and that no server is returned; `go test ./internal/server/ -run 'New|Cache'` passes.
- [x] 2.3 In `website/repl`, split `run(args []string) error` from `main`, move `main` to `main_entry.go`, and test preset loading, sidekick parsing, listen/shutdown (`http.ErrServerClosed` and a real listen error), and the success path with an injectable listener. Verify: `go test ./website/repl/` passes; `main_entry.go` defines only `main`; the file is listed in `coverage-exclusions.txt`.

## 3. Image surface to 100%

- [x] 3.1 Finish `internal/registry/image.go` (60 uncovered statements): `extract` shape-mismatch table, `Embed` empty/missing-tensor/len-mismatch errors, `openImageResources` and `buildImageResources` open-failure rollback, `detectImageInput` fallback, `preprocessorSize`/`preprocessorResample` variants, `resolveImage` text-only/injected paths, and `logImagePlan` sources. Verify: `go test ./internal/registry/ -run 'Image|Tiny'` passes and `image.go` is 100%.
- [x] 3.2 Finish `internal/server/image.go` (24 uncovered statements): `imageWorkers` bounds edges, keyword parsing, `handleIMG`/`handleIMGMULTI` error branches, and `mapUnderValuesPairs`. Verify: `go test ./internal/server/ -run 'IMG|Image'` passes and `image.go` is 100%.
- [x] 3.3 Finish `internal/imageproc/imageproc.go` (20 uncovered statements): `ParseCrop`/`ParseResample`/`String`/`ElementCount` tables, `DecodeConfig`/`Decode` error edges, every resampler via `interpolator`, and `normalizeChannel` with `Std=0`. Verify: `go test ./internal/imageproc/` passes and the package is 100%.
- [x] 3.4 Document the tiny-graph fixture in `docs/testing.md` (what it is, where it is built, what it proves without a download). Verify: the documented commands run as written.

## 4. Registry and server

- [x] 4.1 Finish `internal/registry` (registry.go 121, calibration 17, cpu_budget 15, cgroup 13, resources 6, sampler 4): `downloadModel` branches via an `hfhub` fake, publication guards, `selectOutputTensor`, and the entrypoint-only helpers. Verify: `go test ./internal/registry/` passes, the package is 100%, and its floor moves to 100.
- [x] 4.2 Finish `internal/server/script.go` (62) and `server.go` (49): script dispatch/validation errors, command arity, and startup paths. Verify: `go test ./internal/server/` passes and both files are 100%.
- [x] 4.3 Finish `internal/server` snapshot (40), `snapshot_coordinator` (15), `shutdown` (16), `config` (12), `cache` (10), `info` (1), `monitor` (3), `route` (1), `telemetry` (3). Verify: the package is 100% and its floor moves to 100.
- [x] 4.4 Document the new test seams (server fatal seam, snapshot/script fakes) in `docs/testing.md`. Verify: the doc names each seam and the test that uses it.

## 5. Script and core packages

- [x] 5.1 Finish `internal/script` (host 73, math_ops 51, batch 40, embed 32, packed 11, math 6, vector 4, convert 4, config 1, engine 1, compiler 1). Verify: `go test ./internal/script/` passes, the package is 100%, and its floor moves to 100.
- [x] 5.2 Finish `internal/pipeline` (batcher 26, pool 12, pooling 10, pipeline 5, determinism 5). Verify: `go test ./internal/pipeline/` passes, the package is 100%, and its floor moves to 100.
- [x] 5.3 Finish `internal/onnx` (named 17, onnx 2; runtime done in 2.1). Verify: the package is 100% and its floor moves to 100.
- [x] 5.4 Finish `internal/resp` (34). Verify: the package is 100% and its floor moves to 100.
- [x] 5.5 Finish `internal/tokenizer` (reference 20, pairs 10, split 3). Verify: the package is 100% and its floor moves to 100.
- [x] 5.6 Finish `internal/config` (31). Verify: the package is 100% and its floor moves to 100.

## 6. Remaining production packages

- [x] 6.1 Finish `website/repl` (bridge 39, ansihtml 25, stats 17, limits 11, allowlist 5, envelope 4, plus `run` from 2.3). Verify: the package is 100% (with `main_entry.go` excluded) and its floor moves to 100.
- [x] 6.2 Finish `internal/embtop` (resp 26, advice 25, once 14, recommend 11, node 8, attribution 5, stats 2, health 2, fleet 1). Verify: the package is 100% and its floor moves to 100.
- [x] 6.3 Finish `internal/telemetry` (exporter 10, config 8, otlp 5, histogram 1) and `internal/permit` (budget 6, autotune 6, pool 4). Verify: both packages are 100% and their floors move to 100.
- [x] 6.4 Finish the small packages: `embstress` 13, `embverify` 12, `hfhub` 9, `emoji` 3, `contract` 1, `bounded` 1. Verify: each is 100% and each floor moves to 100.

## 7. Flip and acceptance

- [x] 7.1 Set `TOTAL_PROD` to 100 in `coverage-floors.txt` and run `just coverage-gate` on the fixture-complete tree. Verify: it exits zero and reports 100% for every production package.
- [x] 7.2 Plant an uncovered production block, confirm the gate names it, remove it. Verify: `just coverage-selftest` passes and the planted block appears in the gate output.
- [ ] 7.3 Run `just lint`, `just deadcode`, the CGo test job with `-race`, `just bench-smoke`, and `just bench-budgets`. Verify: all pass and the budget ratios stay within the recorded tolerance.
- [x] 7.4 Run the system tests: `just all`, `just verify-embeddings`, `just verify-emb-multi`, `just validate-gems`. Verify: all exit zero with no modification to existing tests.
- [x] 7.5 Record the suite wall-clock against the recorded budget and the benchmark before/after diff in `openspec/changes/coverage-100/validation.md`. Verify: the file cites the commands and the numbers.

## Workflow follow-up

- Archive the change after review, syncing the `coverage-gate` delta into `openspec/specs/coverage-gate/spec.md`.
- Commit the tests, gate changes, and the header/docs updates as one bundle.
