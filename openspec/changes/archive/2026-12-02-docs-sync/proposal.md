# Proposal

## Why

`website/docs/index.html` is the hosted reference, but nothing checks it against the shipped surface: it still omits `EMB.IMG`/`EMB.IMGMULTI` and `CLIENT`, claims only `EMB`/`EMB.MULTI` take `BLOB`/`VALUES`, and its configuration and model lists predate the image path, the limits, and telemetry. `README.md` restates roughly half of `docs/` and carries stale Laya claims (missing `inference_ms`, a generalized envelope that is wrong for `typed-decisions`, and a "byte-for-byte" parity claim the test does not make). Historical artifacts remain in the tree with no inbound references. Fix the content once, then put the hosted reference and README under the same contract check that already guards `commands.json` and `docs/configuration.md`.

## What Changes

- **Hosted reference parity.** Add `EMB.IMG`/`EMB.IMGMULTI` (bytes-only input, URL rejection, `OUTPUTS`, keyed-map/array replies, image limits and caching) and `CLIENT` to the command list; correct the `BLOB|VALUES` positions; complete the configuration example and model options (`image`, limits, `telemetry`, `quantize`, `script_workers`, `script_preload`, `model_subfolder`, `execution_mode`, `tokenize_workers`); name `image_outputs` in `EMB.INFO`; mention `emb-sidekick`, the DNS zone, OTLP, and the Go client in their existing sections. No new top-level section.
- **README simplification.** Cut the 58-line Laya section to a short summary that points at a new `docs/laya.md`; collapse the duplicated command table and shutdown section to a short example plus links to `docs/commands.md` and `docs/operations.md`; keep install, one-liner, and contents. Correct the six factual defects (`usage.inference_ms`, per-checkpoint envelopes, parity wording, the 846 MB reference-vs-site wording, the tokenizer path after a `model_repo` download, and the password example), and the `EMB.IMG` reply shape.
- **Reference corrections.** `docs/commands.md` says a failed `EMB.MULTI` pair yields an error; the server writes `null`. Fix the table and the prose.
- **Dead weight.** Delete `bench/repro/pre4-regression/` (no inbound references, claims `0.4.3.pre4`, links a change that no longer exists); fix `AGENTS.md`'s `.pi/skills/` path; refresh stale counts in `website/README.md`; correct `bench/fargate/README.md`'s host claim and `examples/kitchensink/README.md`'s pinned version and line count.
- **Discovery surfaces.** `website/llms.txt` stops enumerating commands (it links the reference that owns them) and names the missing Markdown sources (`image-models.md`, `dns.md`). `website/PRODUCT.md` treats images as a first-class path and lists the shipped surfaces. The gallery's body copy stops saying "fourteen" against its own fifteen.
- **Drift gate.** Add checks that fail when a documentation surface drifts from the shipped declaration: every command in `internal/contract` appears on `/docs`, no unlisted command-shaped entry appears on `/docs`, each command's declared keywords appear in its `/docs` entry, every accepted top-level configuration key is named on `/docs`, and `README.md` links the command reference that carries the inventory. Runs under `just test`, so the existing CI job picks it up with no new tool or job.
- **Spec corrections.** Record the tenth docs section (Laya) in the section order, scope "source of truth" to the repository's Markdown reference (README plus `docs/`), correct the Laya parity wording, and stop asserting that reply shape depends only on text count.

No runtime, wire, or client behavior changes.

## Capabilities

### New Capabilities

None. The drift gate extends the existing documentation-integrity requirement rather than introducing a near-duplicate capability.

### Modified Capabilities

- `product-docs`: the hosted reference's completeness and source-of-truth relationship, the section order (Laya is the tenth), the Laya parity statement, and a check covering the hosted surface and README against the command contract and accepted configuration keys.
- `product-site`: the site's claim-traceability rule now names the repository's Markdown reference as a whole (`README.md` and `docs/*.md`), because the Laya detail moves to `docs/laya.md`.
- `site-deployment`: the `/llms.txt` summary states the reply-shape rule accurately for the shipped commands instead of asserting it follows only the number of texts.

## Impact

- Documentation only: `README.md`, `docs/commands.md`, new `docs/laya.md`, `docs/testing.md`, `AGENTS.md`, `website/docs/index.html`, `website/llms.txt`, `website/PRODUCT.md`, `website/demos/index.html`, `website/README.md`.
- Removed: `bench/repro/pre4-regression/`.
- Tests: new `internal/contract` surface test and an extension of `internal/config/docs_test.go`; no production code, API, dependency, or configuration change.
- Tooling: `impeccable` is not installed in this workspace, so the `product-site` detector step cannot run until it is; the change records that rather than silently skipping it.
