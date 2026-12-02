## MODIFIED Requirements

### Requirement: README is the source of truth for every claim

Every capability, command, reply shape, number, or output rendered on the site
MUST be traceable to the repository's Markdown reference — `README.md` and
`docs/*.md` — or to `BENCHMARK.md`, `examples/scripts/`, or the shipped code.
The site MUST NOT introduce a claim the repository does not support. A claim
about an input path, model branch, or distribution channel MUST be implemented
by the shipped scripts or the server; a claim that a shipped script explicitly
documents as unavailable MUST NOT appear.

#### Scenario: A rendered command exists in the reference

- **WHEN** the site displays a Redis command and its reply
- **THEN** that command and that reply shape appear in `docs/commands.md`, which `README.md` links

#### Scenario: A number carries its provenance

- **WHEN** the site displays a measured number
- **THEN** the number appears in `BENCHMARK.md` with its machine and method, and the site either states that provenance or omits the number

#### Scenario: An absent commercial fact stays absent

- **WHEN** the site is reviewed for commercial claims
- **THEN** it contains no customers, logos, testimonials, pricing, hosted-service implication, or service-level commitment

#### Scenario: An input path is implemented before it is advertised

- **WHEN** the site names an input the product accepts
- **THEN** a shipped script or the server implements that input, and any input a shipped script documents as unavailable is either omitted or stated as unavailable

#### Scenario: A version string is generated, never typed

- **WHEN** the site displays a version
- **THEN** that value derives from `VERSION` rather than being transcribed by hand

#### Scenario: Pre-1.0 status is stated

- **WHEN** the site makes a readiness claim
- **THEN** the page states that the project is pre-1.0 and that interfaces may still move, or the readiness claim is removed
