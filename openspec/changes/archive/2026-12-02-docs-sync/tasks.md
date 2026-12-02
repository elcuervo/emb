# Tasks

## 1. Drift gate first

- [x] 1.1 Add `internal/contract/surface_test.go`: parse `website/docs/index.html` and `README.md`, assert every `contract.Docs` name appears as a `/docs` `<dt>` first token, no command-shaped `<dt>` names an undeclared command, each declared keyword appears in its `<dd>` slice, and `README.md` links `docs/commands.md`. Verify `go test ./internal/contract/ -run TestDocsSurface -count=1` runs and fails naming only the known gaps (`EMB.IMG`, `EMB.IMGMULTI`, `CLIENT`).
- [x] 1.2 Extend `internal/config/docs_test.go` with a hosted-surface check: every leaf from `configYAMLKeys` appears as a delimited token on `website/docs/index.html`. Verify `go test ./internal/config/ -run TestHostedDocs -count=1` lists the missing keys (`admission_timeout`, `max_command_bytes`, `max_image_bytes`, `max_image_pixels`, `max_images`, `max_pairs`, `max_texts`).
- [x] 1.3 Document both checks in `docs/testing.md` beside the existing reference-table check. Verify the file states the command and config surfaces and the `just test` entry point.

## 2. Hosted command surface

- [x] 2.1 Add `EMB.IMG` and `EMB.IMGMULTI` to the `/docs` command list with bytes-only input, URL rejection, `OUTPUTS`, keyed-map/array/null replies, image caching, and the image limits. Verify the contract command-set check passes.
- [x] 2.2 Correct the reply-format prose: `BLOB`/`VALUES` positions for `EMB.IMG` (after the model) and `EMB.IMGMULTI` (before the first pair), and the statement that only `EMB`/`EMB.MULTI` accept a keyword. Verify the keyword check passes for every declared command.
- [x] 2.3 Add the `CLIENT` row and note that `max_concurrent_requests` covers all six inference commands, and add `image_outputs`/`quantization`/`model_bytes` to the `EMB.INFO` entry. Verify the reverse `<dt>` check reports no undeclared command and the `EMB.INFO` text matches `docs/commands.md`.

## 3. Hosted configuration surface

- [x] 3.1 Complete the `/docs` configuration example with `image`, `image_preload`, `max_images`, `max_image_bytes`, `max_image_pixels`, `max_command_bytes`, `max_texts`, `max_pairs`, `admission_timeout`, and `telemetry`. Verify the hosted-key check passes.
- [x] 3.2 Complete the model-options list with `quantize`, `script_workers`, `script_preload`, `model_subfolder`, `onnx_file`, `tokenizer_repo`, `image`, `allow_spinning`, `inter_op_threads`, `execution_mode`, and `tokenize_workers`, using the defaults in `docs/configuration.md`. Verify the hosted-key check reports an empty missing list.
- [x] 3.3 Mention `emb-sidekick`, the DNS zone, OTLP export, and the Go client recipe in the existing Operations/Clients prose and anchors, without adding a top-level section. Verify the table of contents still has exactly ten sections and `python3 website/tools/published-tree.py` passes.

## 4. README and repository reference

- [x] 4.1 Create `docs/laya.md` carrying the current README detail with the corrections: `usage.inference_ms`, per-checkpoint envelopes settled from the export metadata rather than the old generalization, parity described as four decimal places with exact token counts, the 846 MB graph described as the local fp16 reference rather than the site's mount, and the post-download tokenizer path. Verify `go test ./internal/server/ -run 'TestLayaParityCorpus|TestLayaInt8' -count=1` passes and every command in the document matches `scripts/laya.lua`.
- [x] 4.2 Rewrite `README.md`: replace the command table with one example per major path plus a `docs/commands.md` link, replace the shutdown section with a summary plus `docs/operations.md#shutdown`, replace the Laya section with a short orientation plus `docs/laya.md`, fix the password example, and fix the `EMB.IMG` reply shape. Verify the README link check passes and every relative link target exists.
- [x] 4.3 Correct `docs/commands.md`'s `EMB.MULTI` partial-failure description from an error in the slot to `null`, in both the table and the prose. Verify the text matches the `WriteNull` path in `internal/server/server.go`.
- [x] 4.4 Add `docs/laya.md` to the README contents table. Verify the table names it and the link resolves.

## 5. Discovery surfaces and counts

- [x] 5.1 Update `website/llms.txt`: remove the command enumeration, state the reply-shape rule for text and image commands, link the reference that owns the inventory, and add `image-models.md` and `dns.md` to the Markdown sources. Verify `python3 website/tools/published-tree.py` passes and no command names remain in the body.
- [x] 5.2 Update `website/PRODUCT.md`: treat images as a first-class path and list `EMB.IMG`/`EMB.IMGMULTI`/`SHUTDOWN`/`CLIENT` among the shipped surfaces. Verify `python3 website/tools/stamp-version.py --check` passes.
- [x] 5.3 Make the gallery's body copy agree with its descriptor and its own list: "fifteen demos" / "fifteen plates" everywhere in `website/demos/index.html`. Verify the count matches the 15 entries and `python3 website/tools/stamp-pages.py --check` passes.
- [x] 5.4 Refresh `website/README.md`'s stale tree counts. Verify the counts match `ls website/demos`.

## 6. Dead weight

- [x] 6.1 Delete `bench/repro/pre4-regression/`. Verify `git grep` finds no reference outside archived history.
- [x] 6.2 Fix `AGENTS.md`'s two `.pi/skills/` paths to `.agents/skills/`. Verify both directories named exist.
- [x] 6.3 Confirm the `product-docs` delta records the tenth section and the corrected parity wording, and that no main-spec edit is made before archive. Verify `openspec validate docs-sync` passes.

## 7. Integration verification

- [x] 7.1 Run `nix develop --command bash -c 'go test ./internal/contract/ ./internal/config/ -count=1'` and confirm both gates pass against the edited surfaces.
- [x] 7.2 Run `nix develop --command bash -c 'golangci-lint run ./internal/contract/ ./internal/config/ && go vet ./internal/contract/ ./internal/config/'` and confirm no findings.
- [x] 7.3 Run the site checks: `python3 website/tools/stamp-version.py --check`, `stamp-presets.py --check`, `stamp-examples.py --check`, `stamp-pages.py --check`, `published-tree.py`, and `website/tools/demos/fetch-poe.py --verify`; confirm all pass.
- [x] 7.4 Run `impeccable detect --json` over the changed HTML/CSS and resolve or record its findings; if the CLI still cannot be installed, stop and obtain an explicit user waiver recorded in the change before marking this task done.
- [x] 7.5 Render the site locally (`just website-dev` or `just website`) and confirm `/docs` shows the image commands, the completed configuration block, and the ten-section order at desktop and phone widths.

## Workflow follow-up

- Archive the change after review; the deltas for `product-docs`, `product-site`, and `site-deployment` sync into `openspec/specs/`.
- The static site deploys from `main`; the sandbox under `website/repl/` is unchanged, so no `just sandbox-deploy` is required.
