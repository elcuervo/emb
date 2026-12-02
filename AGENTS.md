# AGENTS.md

Guidance for coding agents working in this repository.

## What this is

`emb` — a Redis-protocol text-embeddings server in Go (ONNX Runtime via CGo; RESP2 by default with opt-in RESP3 via `HELLO 3`, and `BLOB|VALUES` reply formats on `EMB`/`EMB.MULTI`), with Ruby client gems (`gems/emb`, `gems/emb-server`). Models: `internal/{onnx,pipeline,registry,server,config,tokenizer,hfhub}`, entrypoint `cmd/emb`, binary `bin/emb`, version in `VERSION`. OpenSpec change proposals live in `openspec/changes/` (see `.agents/skills/` for the workflow).

## The single most important thing: run everything inside `nix develop`

The host shell has **no `go`** (`go: command not found`). The Nix dev shell provides the toolchain AND the CGo/runtime environment:

- Tools: `go`, `gopls`, `golangci-lint`, `just`, `python3`, `redis`, `ruby_3_4`, `bundler`, `act`, `xan`
- Website tools (same shell, plus `nix develop .#website` on its own): `agent-browser`,
  `nodejs_22`, `wrangler` (the Cloudflare CLI, from its own `nixpkgs-wrangler`
  pin so it stays substitutable), `flyctl` (the Fly.io CLI for `just
  sandbox-deploy`), `imagemagick`, `pngquant`, `optipng`, `jpegoptim`,
  `cwebp`, `tidy`, and `python3Packages.pillow`/`numpy` for image measurement.
  `just website-browser` fetches Chrome for Testing once; `nix profile install
  .#agent-browser` puts the CLI on the host `PATH` for editors and agent harnesses,
  and `nix profile install .#wrangler` / `.#flyctl` do the same for the deploy CLIs.
- The site's console is backed by the sandbox under `website/repl/`. `just
  website-dev` starts the site, a local bridge and a local `emb` together (it
  binds `0.0.0.0`, so a phone on the same network can drive it; `bind=127.0.0.1`
  keeps it local), so the live panel can be exercised without deploying. The
  bridge also runs one `emb-top` producer and serves its frames read-only at
  `/stats` (`http://localhost:8081/stats` under `just website-dev`). `just
  website` alone serves the published tree, which loads the module from
  `cli.emb.is` — use it for `website-ink` and the published-tree check.
  **The sandbox under `website/repl/` is deployed by hand: any change to it
  (the bridge, `terminal.js`, the pages it serves) requires `just
  sandbox-deploy`.** CI deploys only the static site; a merged push never
  reaches `cli.emb.is` on its own.
- The dependency lists are split in `flake.nix`: `serverDeps` (Go, ONNX, Redis, Ruby)
  and `websiteDeps` (browsers, image tools), behind `devShells.{default,server,website}`.
  `nix develop` = both, so every command documented here keeps working. Anything added
  to `websiteDeps` must stay substitutable — check with
  `nix-store -qR $(nix eval --raw .#devShells.aarch64-darwin.website.drvPath) | grep '\.source.*\.drv$'`
  (that is how `firefox` was caught building from source on darwin).
- `flake.nix` `shellHook` exports `CGO_CFLAGS`/`CGO_LDFLAGS`, `C_INCLUDE_PATH`, `LIBRARY_PATH`, and — critically for running the server — `DYLD_LIBRARY_PATH`/`LD_LIBRARY_PATH` pointing at the nix **onnxruntime** lib.

**First entry may take a while** (builds/fetches onnxruntime + libtokenizers once).

```bash
nix develop            # interactive shell
nix develop --command bash -c 'go test ./internal/server/'   # one-shot
```

Running the server binary **outside** the dev shell fails with
`Error loading ONNX shared library .../bin/libonnxruntime.1.dylib` — always run it
inside `nix develop` (or pass `-ort-lib <nix-store-path>/lib`, the directory
form; it overrides the co-located runtime picked up first).

## Standard checks (`just`)

All targets assume you are inside `nix develop` (the justfile's `ort_lib` variable
greps `DYLD_LIBRARY_PATH` for the nix onnxruntime path; empty → runtime server
steps in `just all` may fail to find the ORT library).

| Command | What it runs |
|---|---|
| `just test` | `go test ./...` |
| `just verify-harness` | `CGO_ENABLED=0 go test ./internal/resp/... ./internal/embverify/... ./cmd/emb-verify/ ./cmd/emb-multi-verify/` — no server, model, or ONNX |
| `just deadcode` | `go tool deadcode ./...` filtered by `deadcode-allow.txt`; fails on any unreachable production function not on the documented test-seam list |
| `just cover` | per-package statement coverage + total |
| `just verify-embeddings` / `just verify-emb-multi` | reference-embedding checks; need a downloaded model (the Python reference also needs `sentence-transformers`) |
| `just lint` | `golangci-lint run ./...` **then** `go vet ./...` (this is the "go vet" check) |
| `just format` | `golangci-lint fmt ./...` (gofmt + goimports) |
| `just build` | CGo build with `-ldflags "-X main.version=$(cat VERSION)"` → `bin/emb` |
| `just all` | `just test` + `just build`, then starts a server on **127.0.0.1:16379** (`test-two-models.yaml`) and runs the Ruby client suite (`cd gems/emb && bundle exec rake`) |
| `just validate-gems` | build + install + validate both gems locally |
| `just bench` / `baseline` | Go benchmarks over every package / the same, tee'd to `benchmark-baseline.txt` |
| `just bench-script` | the scripted-inference benchmarks (`BenchmarkScript*`); needs `just download-model` |
| `just bench-budgets` | enforces the scripted-inference budgets (latency parity, metal parity, memory, throughput scaling) — the benchmark regression gate; needs a model |
| `just bench-host-check` | the validation host contract: architecture, effective CPU allowance and its source, memory limit, sampled steal and throttle, and the qualified/unqualified verdict with the failed property (exits non-zero when unqualified) |
| `just bench-smoke` | the per-change autotune smoke gate (`EMB_BENCH_SMOKE=1`): behavioural assertions on the real sampler and session pool against `testdata/laya`, no download, no Docker, ~70 s |
| `just bench-cache-size size="auto"` | server with `-cache <size>` + `redis-benchmark` hit path |
| `just website-presets` / `website-presets-check` | rewrite / verify the sandbox preset SHA1s stamped into the site (CI runs `--check`) |
| `just bench-ruby config="bench-cpu-partition.yaml"` | CPU-partitioned client harness (`app_cpus`/`bench_cpus` vars, taskset on Linux) |
| `just version` / `tag` / `release` | read/bump VERSION, tag and push the tag |
| `just clean` | remove `bin/` |

Equivalent direct commands (inside the dev shell):

```bash
go build ./... && go vet ./...            # compile + vet
go test ./internal/server/ -count=1       # uncached server tests
golangci-lint run ./...

# Faster targeted loops for the four core packages (what a small change needs)
golangci-lint run ./internal/bounded/ ./internal/script/ ./internal/onnx/ ./internal/server/
go test ./internal/server/ ./internal/script/ ./internal/onnx/ ./internal/bounded/ -count=1
```

## Benchmarks and preset edits

- **Performance validation.** `docs/performance-validation.md` is the contract: which hosts may
  produce reference evidence (`just bench-host-check`), what a recorded bundle is
  (`bench/fargate`), and what the per-change smoke gate asserts (`just bench-smoke`, plus
  `bash bench/smoke/verify-gate.sh`, which proves the gate fails on the four planted
  regressions). Absolute numbers are never comparable across hosts.
- **Benchmark / regression gate.** `just bench-script` prints the `BenchmarkScript*` numbers; `just bench-budgets` enforces the budget tests (`EMB_BENCH_BUDGETS=1`) — the regression gate for scripted-inference latency, metal parity, memory, and throughput scaling. Both need a downloaded model (`just download-model`). On a shared/busy host the recorded baseline ratio is the gate; only set `EMB_BENCH_REFERENCE=1` on a quiet reference machine. To compare against the base, run the same target in a detached worktree at `HEAD` (`git worktree add --detach /tmp/emb-base HEAD`, symlink `models/`) so uncommitted work is never stashed.
- **Preset Lua edits.** Any byte change to a preset (`scripts/{laya,snake,pacman}.lua`, `website/repl/presets/*.lua`) changes its SHA1, and the site calls presets by that SHA1. Re-stamp with `just website-presets`, verify with `just website-presets-check`; CI runs `--check` and fails on drift. `website/repl/presets/*.lua` are symlinks into `scripts/`.

## Ruby client checks (`gems/emb`)

- Unit/integration specs: `cd gems/emb && bundle exec rake` — **requires a server running on port 16379** (`./bin/emb -config test-two-models.yaml -listen 127.0.0.1:16379`, inside `nix develop`).
- Lint: `cd gems/emb && bundle exec rubocop`.
- Bench harness: `bundle exec rake bench` (server must be running).

## Timing-sensitive batcher tests (fixed, keep deterministic)

The batcher tests in `internal/pipeline/batcher_budget_test.go` were
timing/ordering-sensitive and flaked on this machine and in CI. They now use
gated fakes (`gatedTok`/`gatedSession`) plus white-box queue observation
(`waitQueued`) instead of sleeps, so run boundaries and the
async-tokenization overlap proof are deterministic regardless of machine
speed or load. Keep them that way: don't reintroduce `time.Sleep`-based
wall-clock assertions there.

## Working with OpenSpec changes

- Active changes: `openspec list`; per-change status/artifacts: `openspec status --change <name> --json`; validate: `openspec validate <name>`.
- Skills in `.agents/skills/`: `openspec-propose` (create changes), `openspec-apply-change` (implement tasks, mark `- [ ]` → `- [x]` in `tasks.md`), `openspec-archive-change` (sync delta specs → `openspec/specs/`, move to `openspec/changes/archive/`), `openspec-explore`, `openspec-sync-specs`.
- Implemented-but-uncommitted work is the norm mid-change; commit as a bundle with the change's artifacts.

## Quick reference

```bash
# one-shot inside the dev shell
nix develop --command bash -c 'go vet ./... && go test ./internal/server/ -count=1'

# build + smoke server (inside dev shell)
just build
./bin/emb -config test-two-models.yaml -cache auto -listen :16379   # then redis-cli -p 16379 EMB minilm "hello world"
```