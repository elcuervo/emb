## MODIFIED Requirements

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

### Requirement: The docs document the Laya decision-model integration

The docs surface SHALL document the Laya decision-model path: mounting an export bundle as a scripted model, preloading the `laya.lua` preset, and the `EMB.EVSHA` wire contract — state as `KEYS` text (Python-style serialization for structured states), questions as a JSON object whose criteria label order is significant, the optional config envelope (`max_len`, `head_max_len`, `min_seq`, `min_markers`, `temperature`, `temperature_by_options`), the question schema (`choice`/`score`/`noul`), and the calibration clamps (temperatures outside [0.5, 5.0] clamp; non-numeric values answer with 1.0). It SHALL state the parity basis (the vendored corpus pins the preset's answers within 1.5e-4 and its token counts exactly) and SHALL note that the website sandbox serves a miniature stand-in whose numbers are not judgments.

#### Scenario: A reader can reproduce the command

- **WHEN** a reader follows the docs section with a local `emb` and an export bundle
- **THEN** the documented command and config envelope run the same preset and produce the documented payload shapes

#### Scenario: The sandbox stand-in is called out

- **WHEN** the docs mention the sandbox decision demo
- **THEN** they state that the sandbox runs the 32-hidden miniature for mechanism only, and point to the published checkpoints for real answers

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
