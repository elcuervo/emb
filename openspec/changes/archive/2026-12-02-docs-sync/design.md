# Design

## Context

See `proposal.md` — Why. The repository already has two documentation drift guards: `just commands-check` diffs `commands.json` against `internal/contract`, and `internal/config/docs_test.go` reflects over the accepted YAML keys and checks `docs/configuration.md`'s reference tables in both directions. The hosted reference (`website/docs/index.html`) and `README.md` sit outside both. CI's `site` job checks version stamps, preset digests, page metadata, the published tree, and the demo corpus, but no content against the code.

Constraints:

- The contract is stdlib-only and CGO-free; it is the declared single source of the command surface (`Name`, `Grammar`, `Keywords`, `Reply`).
- Website pages are static, hand-written HTML with inline component classes; there is no template step for prose.
- `product-docs` forbids a new top-level docs section; `site-deployment` says `/llms.txt` is a map, not a copy of the reference.
- `README.md` is currently both the index and the Laya manual; `docs/` already owns command, config, operations, scripting, and image reference text.

## Goals / Non-Goals

**Goals**

- `/docs` states the shipped command surface, keyword positions, configuration keys, and the image path without adding a top-level section.
- `README.md` becomes an index + quick start, with the Laya detail in `docs/laya.md`.
- A failing test, not review, catches the next command or config key that reaches the code without reaching the reference.
- Remove the historical artifacts that no longer describe the tree.

**Non-Goals**

- No runtime, wire, gem, or configuration behavior change.
- No generator for the `/docs` command prose; the per-command descriptions stay hand-written.
- No redesign of the site's visual system; `DESIGN.md` is untouched unless the user approves a durable change.
- No re-measurement of benchmarks or Laya parity numbers; the change corrects claims to what the existing tests assert.

## Decisions

### D1 — The drift gate is two Go tests in the packages that own the contract

`internal/contract/surface_test.go` reads the three surfaces and compares them to `Docs`; `internal/config/docs_test.go` gains a hosted-surface check beside the existing reference-table check.

Parsing is stdlib only: read the file, `html.UnescapeString`, strip tags with a small regex, then:

- `/docs` command set: every `<dt>` first token (split on whitespace) must be a declared `Name`; every declared `Name` must appear as some `<dt>` first token. `EMB.SCRIPT LOAD` therefore matches `EMB.SCRIPT`.
- Keywords: for each command, the text from its `<dt>` to the matching `</dd>` must contain each `Keywords` token as a standalone word.
- README: it must contain a link whose target is `docs/commands.md`; no per-command table is required.
- Config keys: every top-level field of `Config` (its `yaml` tag) must appear on `/docs` as a delimited token; nested model and image-preset fields remain `docs/configuration.md` reference material.

Alternative rejected: generating the `/docs` command list from `commands.json`. It makes name drift impossible but forces 100+ lines of bespoke prose into a data file, or loses it; the gate costs ~120 lines and no content model change.

Alternative rejected: a Python checker in the `site` CI job. It would duplicate contract knowledge outside the package that owns it and add a second place to update. `just test` already runs in CI on every change, and the existing docs check already reads repository files.

### D2 — `README.md` keeps ownership of the product, not the manual

The command table becomes one example command plus a link to `docs/commands.md`; the shutdown section becomes a two-line summary plus a link to `docs/operations.md`; the Laya section becomes a short orientation plus a link to a new `docs/laya.md` that absorbs the current detail and the corrected claims.

Keeping the Laya detail in the repository's Markdown (not moving it to the website) preserves `product-docs`' "the repository's Markdown reference remains the source of truth". Linking to the website instead would invert that relationship.

Alternative rejected: leave the table and Laya section in place and only fix the errors. It leaves ~50% of the README as duplication, which is the maintenance cost that produced the drift.

### D3 — Image content enters `/docs` as subsections, not a section

`EMB.IMG`/`EMB.IMGMULTI` rows go into the existing Commands list; input rules, `OUTPUTS`, reply shapes, image caching, and limits go under the existing Commands/Configuration structure. The section order in `product-docs` gains only the already-shipped Laya section.

Alternative rejected: a new "Image models" top-level section. It contradicts the committed order and would need its own design pass; the image path is a command family, not a new capability area of the page.

### D4 — `/llms.txt` links the inventory instead of listing it

The blockquote stops enumerating commands; the Reference section points at `/docs/`, `/scripting/`, `/gem/`, and `commands.json`. The Markdown-source list gains `image-models.md` and `dns.md`.

Completing the enumeration instead would create a fourth surface to gate and would contradict `site-deployment`'s "map, not a copy" requirement.

### D5 — Historical artifacts are deleted, not archived

`bench/repro/pre4-regression/` is removed. It has no active inbound reference, its README links a change that does not exist, and its numbers describe `0.4.3.pre4`; git history is the archive.

Alternative rejected: move it under `openspec/changes/archive/`. That would imply it is a change artifact, which it is not.

### D6 — The detector gate is explicit, not silently skipped

`product-site` requires `impeccable detect --json` over changed HTML/CSS. The CLI is not installed here. The apply phase must either make it available or record an explicit user waiver before editing site HTML; a task cannot mark itself done by skipping the detector.

## Risks / Trade-offs

- [Gate overfits today's HTML] → The checks use only the contract's own fields (`Name`, `Keywords`) and require no prose shape; if a layout change keeps the `<dt>`/`<dd>` component, the gate holds. A rewrite of that component is a legitimate signal to update the check alongside it.
- [Keyword matching produces false positives] → The `<dd>` slice is scoped per command and the failure message names the command and token; the first failing run is expected to list the image commands (the intended signal).
- [Config key matching matches substrings] → Match delimited tokens and `<code>` values; `image` must not pass on `image_preload` alone.
- [README loses useful at-a-glance commands] → Keep one copy-paste example per major path (`EMB`, `EMB.IMG`) above the link.
- [Laya detail moves and the site bites] → `docs/laya.md` is linked from README and from the docs page's existing Laya section; the site's parity statement is corrected in the same change.
- [Detector unavailable] → D6: block, do not fake.

## Migration Plan

Documentation-only, no deployment sequence. Land as one bundle: content edits, `docs/laya.md`, the two test files, and the deletions. Rollback is a revert of that commit; `commands.json`, the specs, and the runtime are untouched.

## Detector record

`impeccable detect website/docs/index.html website/demos/index.html --json`
(v4.13.0) reported two warnings, both `cream-palette` at line 0 of each page,
naming the `#F3F0E8` paper ground. Recorded, not resolved: that ground is the
established world fixed by `DESIGN.md` and the `product-site` palette
requirement, and neither warning names an element this change edited. No
`DESIGN.md` change was proposed.

## Open Questions

- The exact `max_len` / `head_max_len` envelope for `typed-decisions` and `multilingual` is not recorded consistently in the repo; the apply phase must settle it from the exports' own `config.json`/design records before writing them into `docs/laya.md` and the site.
