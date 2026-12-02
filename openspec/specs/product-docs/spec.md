# product-docs Specification

## Purpose
The `emb` reference documentation surface (`website/docs/`) is the hosted form
of the command, configuration, scripting, operations, and benchmark facts that
`README.md` already carries. It exists so the landing page can stay a poster:
a reader who has decided to try `emb` gets the specifics without leaving the
site, and a reader who is still deciding is not asked to read a manual.

## Requirements

### Requirement: The docs surface is the hosted form of the reference

The site SHALL carry a documentation surface at `website/docs/index.html`.
The repository's Markdown reference — `README.md` and `docs/*.md` — remains the
source of truth; the docs surface MUST NOT introduce a capability, command,
reply shape, configuration key, or number the repository does not support, and
it MUST NOT contradict that reference, `BENCHMARK.md`, `examples/scripts/`, or
the shipped code. The reference it carries SHALL name the same fields and the
same scope the shipped `docs/commands.md` and `docs/operations.md` name for each
command and counter, so a surface entry cannot describe an older wire shape than
the version the surface stamps.

#### Scenario: A documented command exists in the reference

- **WHEN** the docs surface presents a Redis command, its arity, or its reply shape
- **THEN** that command, arity, and reply shape appear in `docs/commands.md`, and `README.md` links that reference

#### Scenario: A documented number carries provenance

- **WHEN** the docs surface presents a measured number
- **THEN** that number appears in `BENCHMARK.md` together with the machine and method or the reproduction command that produced it

#### Scenario: A single fact has one home

- **WHEN** a fact appears on both the landing page and the docs surface
- **THEN** the docs surface carries the complete form of the fact, the landing carries at most one line of it, and the two cannot disagree about a value

#### Scenario: A reply's fields reach the surface

- **WHEN** a command's reply gains a field and the shipped `docs/commands.md` names it
- **THEN** the docs surface's entry for that command names the same fields, so a reader on the site cannot learn an older wire shape than the version the surface stamps

#### Scenario: A counter's scope reaches the surface

- **WHEN** a counter's scope changes in the shipped code and `docs/operations.md` states the new scope
- **THEN** the docs surface states the new scope rather than the one the previous release had

#### Scenario: The surface names no field the release does not emit

- **WHEN** the surface's command and reply entries are checked against the shipped code
- **THEN** every field they name is one the server emits

### Requirement: The docs surface is ordered for an operator who already runs Redis

The docs surface SHALL present its sections in this order: **Install → first
vector**, **Commands**, **Replies and protocol**, **Configuration**, **Lua API**,
**Operations**, **Benchmarks**, **Clients and framework integration**, **Status
and version**, **Laya decision models**. Each section MUST be reachable by an
in-page anchor so the landing page can link to the section it means.

#### Scenario: A reader gets a vector without leaving the page

- **WHEN** a reader opens the docs surface with no prior knowledge of the project
- **THEN** the first section provides the install command, the start command, and a Redis client command whose reply is an embedding

#### Scenario: The order follows the reader's questions

- **WHEN** the sections are reviewed
- **THEN** commands precede configuration, configuration precedes the Lua surface, and the Lua surface precedes operations

#### Scenario: The landing can deep-link

- **WHEN** the landing page links to the docs surface
- **THEN** it targets a stable anchor for a specific section or command rather than the surface's top

### Requirement: The docs surface inherits the poster's world instead of forking it

The docs surface SHALL reuse the landing page's design system: the same token
set, the same self-hosted font families, the same text-size floors, the same
contrast rules, and the same reduced-motion and print behaviour. It MUST NOT
introduce a second palette, a fourth font, a card grid, rounded panels,
gradients, drop shadows, or a second accent colour. Where the shared stylesheet
hides or replaces a control at a breakpoint, the docs surface MUST carry the same
replacement the landing uses rather than losing the affordance.

#### Scenario: Tokens are not duplicated

- **WHEN** a value is needed on both surfaces
- **THEN** it is defined once in the shared stylesheet and consumed by both, and the docs-only stylesheet carries page-specific rules only

#### Scenario: The axis does not leak

- **WHEN** the docs surface is rendered
- **THEN** it carries no signal axis or spine geometry, because that geometry is derived from the hero composition the docs surface does not have

#### Scenario: The floors hold on the second surface

- **WHEN** the docs surface is rendered at the 1086px reference frame and on a 390px viewport
- **THEN** no technical text computes below 12px and 14px respectively, and every text colour meets WCAG AA against its own ground

#### Scenario: A breakpoint does not remove a control

- **WHEN** the docs surface is rendered below the width at which the shared stylesheet hides the primary masthead navigation
- **THEN** the masthead carries the same disclosure the landing uses, its destinations are reachable with the keyboard alone, and each is at least the committed target size

#### Scenario: A control is not reduced below the pointer minimum

- **WHEN** the docs surface renders a link or control at a scale this page sets for itself rather than inheriting the landing's
- **THEN** its rendered box still meets the 24x24 minimum, so shrinking a wordmark for a reference masthead cannot silently shrink its target

### Requirement: The docs surface needs no build step, no network, and no CDN

The docs surface SHALL be static HTML with relative asset paths. It MUST render
completely when opened over `file://`, MUST NOT require a bundler or a package
installation to view or to edit, and MUST NOT load any script, style, or font
from a third-party origin.

#### Scenario: Opened from disk

- **WHEN** `website/docs/index.html` is opened directly from the filesystem
- **THEN** its text, layout, and code specimens render, and no request leaves the filesystem

#### Scenario: Edited by hand

- **WHEN** a section is added or corrected
- **THEN** the change is complete without running a build, a generator, or a dependency install

### Requirement: The docs surface is scannable and accessible

The docs surface SHALL be structured for comprehension: a single `<h1>`, a
document outline that never skips a level, a table of contents or equivalent
in-page navigation, one heading per command or configuration topic, and code
specimens rendered with the site's existing code treatment. Every control MUST
be keyboard-operable, MUST have an accessible name, and MUST meet the site's
committed target size.

#### Scenario: A command is findable

- **WHEN** a reader looks for a specific command
- **THEN** that command has its own heading or definition row with a stable anchor, and its reply shape is shown as a code specimen

#### Scenario: Keyboard and screen reader

- **WHEN** a reader uses only the keyboard or a screen reader
- **THEN** in-page navigation, command entries, and code specimens are reachable and announced in document order

#### Scenario: No information depends on motion

- **WHEN** the reader prefers reduced motion
- **THEN** every section renders immediately and completely, with no content gated behind an animation

### Requirement: The docs surface states what it documents

The docs surface SHALL state the version it documents, generated from
`VERSION` rather than typed by hand, and SHALL state that the project is pre-1.0
with interfaces that may still move.

#### Scenario: The version cannot drift

- **WHEN** `VERSION` changes and the docs surface is regenerated
- **THEN** every version string on the docs surface reflects the new value and no hand-typed version remains

#### Scenario: The reader is warned

- **WHEN** a reader reaches the install section
- **THEN** on the same page they can learn that the project is pre-1.0 and that interfaces may change

### Requirement: The docs surface documents the Lua image story honestly

The docs surface SHALL document what the shipped scripts actually do. Where a
script consumes a model branch that a request path does not populate — the
`examples/scripts/siglip2.lua` image branch — the docs surface MUST say so
explicitly rather than presenting the feature as available.

#### Scenario: The zeroed branch is stated

- **WHEN** the docs surface describes the `siglip2` example
- **THEN** it states that the text branch is used and that `pixel_values` is fed as a constant zero tensor, so image input is not offered by that path

#### Scenario: An unimplemented input path is not advertised

- **WHEN** the docs surface describes supported inputs
- **THEN** it names only the input paths the shipped scripts and server implement

### Requirement: Script API reference and production guide

The documentation surface SHALL carry a script API reference covering every host function available to scripts, and a production scripting guide. The reference SHALL present functions grouped by module (`emb.embed`, `emb.run`/`emb.run_batch`, `emb.tokenize`, `emb.math`, `emb.similarity`/`emb.distance`, `emb.image`), and for each function SHALL state its signature, accepted operand forms (per-element array vs packed `bytes`), return shape, error conditions, and whether it is available only for models with an embedding or image configuration.

The production guide SHALL state, at minimum:

- the determinism and reply-cache contract, including that a script's reply must depend only on (model, script SHA1, args, text), and the one-KEY-plus-ARGV idiom for pairwise scoring;
- how to obtain embeddings (`emb.embed` / `emb.image.embed`) versus raw graph tensors (`emb.run`), and when each is appropriate;
- the packed-buffer workflow for large outputs, and that per-element materialization is the dominant cost when avoided;
- the configured limits (deadline, script size, tensor elements) and how they fail;
- the memory and observability characteristics of scripted models (session count, `script_workers`, how to see them in `EMB.STATS`/`MONITOR`).

Example scripts SHALL be classified as **reference** (maintained, exercised by CI against a testbed model) or **snippet** (illustrative, not maintained), and the docs SHALL say which is which.

#### Scenario: Every host function is documented

- **WHEN** the script API reference is read
- **THEN** each function exposed under `emb.*` by the sandbox is described with its signature, operand forms, and errors

#### Scenario: Similarity and distance semantics are explicit

- **WHEN** the reference documents `emb.similarity` and `emb.distance`
- **THEN** it states that `similarity` returns higher-is-more-similar and `distance` returns lower-is-closer, and lists each supported metric with its formula

#### Scenario: Maintained scripts are distinguishable

- **WHEN** a reader opens the examples directory through the docs
- **THEN** the maintained reference scripts and the illustrative snippets are separated, and the GLiNER2 extractor is listed as maintained

#### Scenario: Production constraints are stated

- **WHEN** the production guide is read
- **THEN** it states the determinism/caching contract, the limits and their failure modes, and how scripted traffic appears in `EMB.STATS` and `MONITOR`

### Requirement: The docs document the Laya decision-model integration

The docs surface SHALL document the Laya decision-model path: mounting an export bundle as a scripted model, preloading the `laya.lua` preset, and the `EMB.EVSHA` wire contract — state as `KEYS` text (Python-style serialization for structured states), questions as a JSON object whose criteria label order is significant, the optional config envelope (`max_len`, `head_max_len`, `min_seq`, `min_markers`, `temperature`, `temperature_by_options`), the question schema (`choice`/`score`/`noul`), and the calibration clamps (temperatures outside [0.5, 5.0] clamp; non-numeric values answer with 1.0). It SHALL state the parity basis (the vendored corpus pins the preset's answers within 1.5e-4 and its token counts exactly) and SHALL note that the website sandbox serves a miniature stand-in whose numbers are not judgments.

#### Scenario: A reader can reproduce the command

- **WHEN** a reader follows the docs section with a local `emb` and an export bundle
- **THEN** the documented command and config envelope run the same preset and produce the documented payload shapes

#### Scenario: The sandbox stand-in is called out

- **WHEN** the docs mention the sandbox decision demo
- **THEN** they state that the sandbox runs the 32-hidden miniature for mechanism only, and point to the published checkpoints for real answers

### Requirement: The docs surface carries the adaptive-capacity capability

The docs surface SHALL document the runtime capacity controller and the process CPU budget inside its existing section order: the `capacity`, `autotune`, `cpu_budget`, `cpu_reserve`, `calibrate`, and model `weight` configuration keys in the configuration section, the autotune observability fields, the process CPU plan fields, the plan's kill switch (`cpu_budget: off`) and the calibration fallback reasons in the operations section, and an adaptive-capacity benchmark subsection in the benchmarks section. No new top-level section SHALL be introduced.

#### Scenario: The configuration keys are documented

- **WHEN** a reader opens the configuration section
- **THEN** it states `capacity` (`auto`, `latency`, `throughput`) and `autotune` (`auto`, `callers`, `off`), their defaults, and the creation-time layout each profile pins

#### Scenario: The observable state is documented

- **WHEN** a reader opens the operations section
- **THEN** it states `script_traffic_class`, `script_inflight`, `script_concurrency_current`, `script_concurrency_target`, and `script_autotune_active`, and names `autotune: off` as the switch that fixes concurrency

#### Scenario: The benchmark subsection exists

- **WHEN** a reader opens the benchmarks section
- **THEN** it carries an adaptive-capacity subsection with the measured figures and the command that reproduces them

#### Scenario: The process budget keys are documented

- **WHEN** a reader opens the configuration section
- **THEN** it states `cpu_budget` (`auto`, `off`, or a positive integer), `cpu_reserve` and `calibrate` with their defaults and precedence, that an explicit `workers` or `intra_op_threads` is never replaced, and that `cpu_budget: off` restores the legacy width rule

#### Scenario: The selected layout and the fallback are documented

- **WHEN** a reader opens the operations section
- **THEN** it states the plan fields the server reports (`cpu_allowance`, `cpu_allowance_source`, `cpu_budget`, `cpu_active_tokens`, `cpu_peak_tokens`, and each model's selected width), the startup cost of the trials, and the reasons a calibrated layout falls back

### Requirement: Adaptive-capacity figures derive from recorded measurements

Every figure on the docs surface that presents adaptive-capacity or autotune
behaviour SHALL be drawn from a measurement recorded in `BENCHMARK.md`, and
SHALL be captioned with the figures it draws. The figures SHALL be composed
from existing design tokens with at most one accent signal.

#### Scenario: A figure's numbers have provenance

- **WHEN** a figure presents a throughput, latency, allowance, or in-flight value
- **THEN** that value appears in `BENCHMARK.md` with its machine, corpus, and reproduction command

#### Scenario: The caption carries the real figures

- **WHEN** a figure is reviewed
- **THEN** its caption states the values the figure draws rather than a qualitative summary

#### Scenario: The figures add no new visual language

- **WHEN** a figure is rendered
- **THEN** it uses the poster's existing atoms — ruled graticule, mono caps labels, small filled marks, one accent — and introduces no second hue, gradient, radius, or shadow

### Requirement: The adaptive-capacity claim is scoped to what was measured

The docs surface MUST attribute the out-of-the-box improvement to the
adaptive-capacity work as a whole, MUST NOT credit the runtime controller alone
with it, and SHALL state that the controller is throughput- and latency-neutral
against the static default it replaced.

#### Scenario: The improvement is attributed correctly

- **WHEN** the docs state the out-of-the-box throughput or latency improvement
- **THEN** they name the pre-change baseline it is measured against and do not present the controller as its sole cause

#### Scenario: The controller's neutrality is stated

- **WHEN** the docs describe what the controller contributes
- **THEN** they state that it adapts the allowance within its cap and refuses to grow under CPU saturation, and that its own effect on throughput and latency is parity

#### Scenario: The guardrails are shown

- **WHEN** the docs present the adaptive-capacity figures
- **THEN** they state that replies are byte-identical under the interleaved A/B harness, that the Ruby client suite passes against the same server, and that `EMB.READY` answers while the controller is active

### Requirement: The Lua section points at the complete reference

The docs surface's Lua scripting section SHALL remain the narrative introduction
— what a script is, one worked example, and the loading-and-calling shape — and
SHALL link to the scripting reference surface for the complete host API, tensor
spec, reply grammar, budgets, and cache identity. It SHALL NOT present a second,
partial copy of the complete form, so a scripting fact has one complete home.

#### Scenario: The docs section links to the reference

- **WHEN** a reader opens the docs surface's Lua scripting section
- **THEN** it links to the scripting reference surface and states that the
  reference carries the complete host surface

#### Scenario: The docs do not fork the reference

- **WHEN** a host function or budget is added to the reference
- **THEN** the docs section is not required to reproduce it, and the two cannot
  contradict each other because the docs defer to the reference

### Requirement: The process-budget claim is scoped to what was measured

The docs surface MUST name the policy that produced each benchmark figure (`cpu_budget: auto` or `cpu_budget: off`), MUST NOT attribute the capacity controller's gains to the process budget or the reverse, and SHALL state that the budget bounds admitted intra-op work rather than physical CPU.

#### Scenario: The policy behind a figure is named

- **WHEN** the docs present a throughput or latency figure for the default configuration
- **THEN** they state that the run used `cpu_budget: auto` with calibration enabled, and which width and session count it selected

#### Scenario: Attributions are not mixed

- **WHEN** the docs state what the process budget improved
- **THEN** they name its own pre-change baseline and do not present the capacity controller's out-of-the-box gains as its effect

#### Scenario: The bound is stated honestly

- **WHEN** the docs describe what the budget limits
- **THEN** they state that it bounds admitted intra-op work, not physical CPU, that tokenization and Go work sit outside it, and that shared embedding and image sessions do not spin under the automatic policy

### Requirement: The operations section documents the fleet pairing with its measured figure

The docs surface's operations section SHALL document `emb-stress` beside
`emb-top`: what the run takes as input, what it offers, what it reports per
endpoint and for the fleet, and that reading the two tools together is what
separates the share a node was offered from the share it served. It SHALL carry
the measured figure with the invocation that reproduced it. No new top-level
section SHALL be introduced.

#### Scenario: The invocation is documented

- **WHEN** a reader opens the operations section
- **THEN** it states the run's own form — a server configuration naming the models exercised, a target that is one address or a DNS name expanded into the node set, and the levels and dwell the run used — with the command that reproduces it

#### Scenario: The pairing is stated

- **WHEN** the section describes what the two tools report
- **THEN** it states that `emb-stress` offers and counts the load while `emb-top` observes the fleet, and that a node offered its share that serves less is the node to look at first

#### Scenario: The figure's numbers carry provenance

- **WHEN** the docs surface presents a value the figure draws
- **THEN** that value appears in `BENCHMARK.md` with the machine, the fleet and the reproduction command that produced it

#### Scenario: No new section is introduced

- **WHEN** the operations section is reviewed
- **THEN** the fleet documentation and its figure sit inside the existing operations section, and the surface's section order is unchanged

#### Scenario: The discovery target's prerequisites are stated

- **WHEN** the section documents a target that is a DNS name expanded into the node set
- **THEN** it states what makes that name resolvable — that the namespace's private hosted zone has to be associated with the VPC the watching task runs in, that per-task address records come from Cloud Map DNS service discovery, and that a private namespace resolves only through the VPC resolver the task was given

#### Scenario: The proxy answer is not mistaken for the fleet

- **WHEN** the section explains how a Fargate fleet's addresses are discovered
- **THEN** it states that a Service Connect client alias resolves to the proxy inside the watching task's own task rather than to the peers, so a name of that form is monitored as one node and not as the fleet, and it names the query that tells an absent name from a zone this VPC cannot see

### Requirement: Documentation matches the implemented surface

The reference documentation SHALL list every configuration key the parser accepts in its reference table, and SHALL NOT document a key the parser rejects. A docs check SHALL verify both directions by reading the reference table. A command-surface check SHALL verify that every command in the server's declaration appears on `website/docs/index.html`, that the hosted surface names no command the declaration does not carry, that each declared keyword appears in that command's hosted entry, and that every accepted top-level configuration key is named on the hosted surface. `README.md` SHALL link the reference that carries the command inventory rather than restate it, and the check SHALL fail when that link is absent. Both checks SHALL run in the repository's ordinary test target, so a pull request fails before publication.

#### Scenario: Undocumented key

- **WHEN** the configuration parser accepts a key
- **THEN** the reference table SHALL document it
- **AND** the docs check SHALL fail when the key is missing from the table

#### Scenario: Key documented only in prose

- **WHEN** a key appears in the reference documentation outside the reference table
- **THEN** the docs check SHALL still report it as undocumented

#### Scenario: Documented key the parser rejects

- **WHEN** the reference table documents a key the parser does not accept
- **THEN** the docs check SHALL fail naming the key

#### Scenario: A declared command reaches the hosted surface

- **WHEN** the server declares a command and the hosted surface omits it
- **THEN** the command-surface check SHALL fail naming the command

#### Scenario: The README points at the inventory

- **WHEN** `README.md` is reviewed for its command coverage
- **THEN** it links the reference that carries the inventory, and the check SHALL fail when the link is absent

#### Scenario: A removed command leaves the surface

- **WHEN** the hosted surface names a command the declaration no longer carries
- **THEN** the command-surface check SHALL fail naming the stale entry

#### Scenario: A keyword reaches its entry

- **WHEN** a command declares `BLOB`, `VALUES`, or `OUTPUTS`
- **THEN** that command's hosted entry SHALL name the declared keywords, and the check SHALL fail when one is absent

#### Scenario: An accepted key reaches the hosted surface

- **WHEN** the configuration parser accepts a top-level key and the hosted surface never names it
- **THEN** the docs check SHALL fail naming the key

#### Scenario: Unimplemented capability claim

- **WHEN** the documentation claims a hardware or execution mode
- **THEN** the claim SHALL be supported by a configuration key the parser accepts or by a recorded measurement
- **AND** an unsupported claim SHALL be treated as a documentation defect
