# Proposal

## Why

Cross-package coverage of the 18 production packages is 89.3% (10,378/11,615 statements): 986 blocks, 1,237 statements, never execute. The gap is concentrated where a silent defect is most expensive — model download and publication (`registry/registry.go`: 121 statements), the script host and math ops (`internal/script`: 224), server script and snapshot handling (`internal/server`: 236), and the image path (`registry/image.go` 60, `server/image.go` 24, `imageproc` 20). The recorded floors (78–97%) ratchet but still permit that gap, and the tiny-ONNX fixture just proved the real image graph can run unconditionally with no download. Closing the gap now makes every production statement execute under a test that asserts its behavior, before the surface grows further.

The target is real coverage, not a number: each newly reached block needs a test with an observable assertion. A test that calls a function only to mark it covered is out of scope.

## What Changes

- Bring all 18 production packages to 100% cross-package statement coverage (`go test -coverpkg=./... ./...`), including `website/repl`.
- **Phase 1 — image surface:** cover the remaining 90 blocks (104 statements) in `internal/registry/image.go`, `internal/server/image.go`, and `internal/imageproc`, using the in-test tiny ONNX graph for the real-graph paths and the existing `newNamedSession` seam plus fake sessions for error/rollback paths.
- **Phase 2 — production packages:** cover the remaining 896 blocks across registry, server, script, pipeline, onnx, resp, tokenizer, config, embtop, telemetry, permit, imageproc, embstress, embverify, hfhub, emoji, contract, and bounded, plus `website/repl`.
- Make single-run 100% achievable without an OS matrix: extract platform and argv decisions into pure helpers (`internal/onnx` library-candidate selection, `website/repl` main body) so both branches are unit-tested on one host. Behavior-preserving refactor only.
- Remove the last structurally unreachable blocks: the `log.Fatalf` startup path becomes a returned error from a testable run function; `main()` shrinks to the process boundary and is the only excluded function in the repository.
- **Coverage gate change:** `coverage-floors.txt` becomes 100 for every production package and `TOTAL_PROD`; `scripts/coverage.sh gate` applies the named `main` exclusion, fails on any uncovered production block, and keeps the cross-package measurement and documented `cmd/*`/`bench/*` exclusions.
- Every added test asserts the block's contract (error value/text, state transition, bytes written, decision taken). Table cases and injected seams are preferred over sleeps and live resources; no new download or network dependency.

## Capabilities

### New Capabilities

None.

### Modified Capabilities

- `coverage-gate`: the per-package floor becomes 100% for every production package; the exclusion set narrows to process entrypoints; the gate fails on any uncovered production block; code that cannot run under test must be reduced to a named process boundary or a pure helper rather than a coverage exception; and tests added for coverage must assert observable behavior.

## Impact

- Tests: internal/{registry,server,script,pipeline,onnx,resp,tokenizer,config,embtop,telemetry,permit,imageproc,embstress,embverify,hfhub,emoji,contract,bounded} and `website/repl`.
- Production (behavior-preserving only): `internal/onnx/runtime.go` candidate selection, `internal/server/server.go` startup error return, `website/repl/main.go` run function; no wire-format, configuration, or API change.
- Tooling: `scripts/coverage.sh` (exclusion filter, gate at 100), `coverage-floors.txt`, `justfile` documentation, and CI only if merging coverage across runs becomes necessary (not expected with the pure-helper approach).
- No new runtime dependency, no new network or model download; the existing `models/minilm` fixture plus the in-test tiny image graph stay the only model inputs.
- Baseline note: this host undercounts registry/server because the gitignored DINOv3 exports lack their `.onnx_data` sidecars. CI downloads them; the implementation starts from a fixture-complete run.
