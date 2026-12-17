# Testing and coverage

Everything runs inside `nix develop`, which provides Go, the ONNX runtime,
`libtokenizers`, and the CGo configuration the server tests need.

## What runs

```bash
just test            # go test ./... (all packages)
just verify-harness  # harness unit tests, no server/model/ONNX (CGO_ENABLED=0)
just lint            # golangci-lint + go vet
just deadcode        # fail on unreachable production functions
just cover           # cross-package statement coverage (report only)
just coverage-gate   # enforce coverage-floors.txt
```

`just all` runs the Go suite, builds the binary, starts a server, and runs the
Ruby client suite. The embedding verifiers (`just verify-embeddings`,
`just verify-emb-multi`) and `just validate-gems` are the end-to-end checks that
accept changes to the test suite. GPU checks are optional and need a real GPU
(or Modal): `just bench-gpu-modal` runs the CUDA image smoke and CUDA-vs-CPU
summary, and `just bench-gpu-sweep` runs the configuration sweep; see
[AWS GPU deployment](aws-gpu-deployment.md) and
[BENCHMARK.md](../BENCHMARK.md#cuda-gpu-modal-t4).

Model- and fixture-dependent tests skip with a named message when their fixture
is absent (`models/minilm`, `models/sigl2-vision`, `models/gliner2`). Run
`just download-model` (and the other `download-*` targets) so they execute
rather than skip. CI downloads the minilm fixture for the CGo job; a skipped
test is reported, never silently treated as a pass.

## Coverage measurement

`just cover` measures **cross-package** coverage:

```bash
go test -coverpkg=./... -coverprofile=/tmp/emb-cover.out -covermode=atomic ./...
```

Cross-package instrumentation credits a package that is exercised only through
a sibling package's tests (for example, `internal/registry` is driven by
`internal/server` tests). The older package-local profile
(`go test ./...` without `-coverpkg`) reports materially lower numbers and is
not used for the gate.

The report prints every package plus two totals:

- **production** — every package except the `cmd/*` entrypoints and the
  `bench/*` harness, which are excluded by design (thin wiring and a
  benchmark driver, not product behavior).
- **whole repository** — everything instrumented, for reference.

## The gate

`coverage-floors.txt` records a floor per production package plus `TOTAL_PROD`,
and the bar is **100%**: a package with a 100 floor fails when any statement
block is unexecuted, even when the percentage rounds to 100.0. The gate
compares covered and total statement counts rather than the printed
percentage, and it prints every uncovered `file:start,end` block for a failing
package. Lower floors are transitional and compare the exact percentage until
that package reaches 100. A production package with no recorded floor fails.

The single exclusion is a production `main_entry.go` that holds exactly one
top-level function, `main`; list it in `coverage-exclusions.txt`. The gate
rejects an entry that is outside the production tree, is not named
`main_entry.go`, defines anything besides `main`, or matches no profile block.
Everything else must execute under a test that asserts its behavior — a test
that only calls a function to mark it covered is not acceptable coverage.

`just coverage-selftest` proves the gate fails on an uncovered block whose
percentage still rounds to 100.0, and that it rejects stale and non-
`main_entry.go` exclusions.

Move each floor up as its package reaches 100; lowering a floor requires a
recorded justification in the change that does it.

## Reference docs checks

`just test` holds the documentation to the shipped declaration in three
directions:

- `internal/config/docs_test.go` reads the reference tables in
  `docs/configuration.md` and checks both ways against the parser's YAML keys:
  an accepted key must have a row, and a row must name an accepted key.
- The same test file checks that every accepted key is named on
  `website/docs/index.html`, so the hosted reference cannot fall behind the
  configuration the binary accepts.
- `internal/contract/surface_test.go` compares `website/docs/index.html` with
  `internal/contract`: every declared command has an entry, no entry names an
  undeclared command, each declared keyword appears in its entry, and
  `README.md` links `docs/commands.md` rather than restating the inventory.

A failure names the file and the command or key, so a pull request that ships a
command or configuration key without the reference fails before publication.

## CI

The `test` job runs the CGo-free packages (config, hfhub, resp, emverify,
tokenizer, the verifier commands). A separate, path-filtered CGo job runs the
rest (`./internal/...` and `./website/repl/`) with the ONNX runtime and the
minilm fixture present, so the measured coverage is enforced rather than
local-only. That job fails on any skipped test that is not listed, with its
fixture or opt-in reason, in `.github/skip-allowlist.txt`; a green run therefore
means the fixture-dependent suites executed rather than quietly disappearing.
The same job runs the race detector over the served path plus the dashboard,
stress, telemetry, and command packages (`just race` mirrors the list), and the
absolute timing/RSS budgets (`EMB_BENCH_BUDGETS=1`) run on the qualified
reference tier rather than a shared CI runner.

The CGo job also sets `EMB_BENCH_SMOKE=1`, so the autotune smoke gate
(`just bench-smoke`) runs on every code change: it drives the production sampler
against the committed `testdata/laya` fixture with no model download, prints one
assertion outcome per line and a final
`emb-smoke: arm=<arm> assertions=N pass=N fail=0 skipped=N` summary per arm (the
scripted `autotune` arm and the plain-`EMB` `control` arm each name themselves),
and the job fails when the autotune arm's summary is absent — a green run has to
mean the gate ran rather than skipped. What it asserts, the host-dependent
skips, and the gate's own self-verification are documented in
[docs/performance-validation.md](performance-validation.md).

## The tiny image graph

`internal/registry/image_model_test.go` builds a minimal ONNX vision model in
the test's temp directory: `pixel_values[batch,3,8,8]` → `ReduceMean(axes=[2,3])`
→ `pooler_output[batch,3]`, one node and no weights. It is written with the same
hand-built protobuf writer style as `internal/onnx/external_data_test.go`, so
the real graph path runs in CI with no download:

- graph autodetection resolves the input (`pixel_values`) and size (`8`),
- the production image pool opens a real named session,
- `RunNamed` and `Embed` execute one batched run and return a normalized row.

Real SigLIP2/CLIP/DINOv3 exports remain covered by the fixture-gated tests in
`internal/registry/image_e2e_test.go` and `internal/server/image_e2e_test.go`;
the tiny graph is not a substitute for those, it removes their skip from the
default suite.

## Test seams

A seam is a package-level function variable whose default is the production
call. It exists only where the failure cannot be produced deterministically —
a process exit, a killed peer, a write fault, a scheduling race — and every seam
has a test that replaces it and asserts the resulting error or state:

| Package | Seams |
|---|---|
| `internal/onnx` | `libraryCandidates`/`initEnvironment` (OS candidate selection), `newSessionOptionsRaw`, `addSessionConfigEntry`, `newInt64Tensor`, `newEmptyTensor`, `namedOutputFromValue` |
| `internal/registry` | `newNamedSession` (pool open/rollback), `imageGraphInputInfo`/`imageGraphOutputInfo`, `modelGraphInputs`/`modelGraphOutputs`, `newHubClient` (downloads), `spawnBackgroundLoad`, `procStatPath`, `systemMemory`, `hostMemory`, `processMemoryInfo`, `processTimes`, `autotuneTick`, `sampleCPUTimes` |
| `internal/server` | `fatalf` (startup exit), `totalSystemMemory`, `openSnapshotFile`/`snapshotReadFile`/`snapshotWriteBuffer` (snapshot faults), the `scriptEncode*` capability helpers |
| `website/repl` | `listenFor` (serve errors), `newUpstream`/`roundTripFor`, `marshalEvent`, `stdoutPipe` |
| `internal/resp` | `dialTimeout` |
| `internal/tokenizer` | `addedTokensFor`, `encodeProbe`, `encodePretokenizedRaw`, `pairTrimByMask` |

Seams are safe because these packages have no `t.Parallel` tests that mutate
them. A seam is never used to skip an assertion: the replacement returns the
error or value the production path cannot be made to produce.
