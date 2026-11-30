# project-versioning

## Purpose

Specifies a unified versioning scheme where the root `VERSION` file is the single source of truth for the Go binary and both Ruby gems.

## Requirements

### Requirement: Root VERSION file

The repo SHALL contain a `VERSION` file at the root containing the current project version as a plain text string (no newline at end, or single line with newline).

#### Scenario: File exists

- **WHEN** the repo is cloned
- **THEN** `VERSION` SHALL exist at the repo root
- **THEN** it SHALL contain a semver string (e.g., `0.1.0`)

### Requirement: All artifacts use same version

The Go binary, `gems/emb`, and `gems/emb-server` SHALL all use the version from the root `VERSION` file.

#### Scenario: just build reads VERSION

- **WHEN** `just build` runs
- **THEN** the Go binary SHALL have its version ldflag set from root `VERSION`
- **THEN** `./bin/emb -version` SHALL print the root VERSION value

#### Scenario: gem build reads VERSION

- **WHEN** `gem build emb.gemspec` runs in `gems/emb/`
- **THEN** the gem version SHALL be read from root `VERSION`
- **WHEN** `gem build emb-server.gemspec` runs in `gems/emb-server/`
- **THEN** the gem version SHALL be read from root `VERSION`

### Requirement: Bump propagates to committed copies

Changing the root `VERSION` SHALL be propagated to every committed copy by the bump entry point (`just version`): the `data-emb-version` elements on the site, the pre-1.0 version named in `website/PRODUCT.md`, and both gem lockfiles. The bump SHALL fail rather than leave any copy stale.

#### Scenario: just version updates the copies

- **WHEN** `just version` edits `VERSION`
- **THEN** `just website-version` SHALL rewrite the `data-emb-version` elements and the `PRODUCT.md` pre-1.0 line from the new value
- **THEN** `bundle` SHALL rewrite both gem lockfiles
- **THEN** `just website-version-check` SHALL pass

### Requirement: CI injects tag version

The release workflow SHALL overwrite the root `VERSION` file with the release tag version before building artifacts.

#### Scenario: Tag push triggers version write

- **WHEN** a tag `v0.2.0` is pushed
- **THEN** the workflow SHALL write `0.2.0` to root `VERSION`
- **THEN** all artifacts SHALL be built with version `0.2.0`

### Requirement: Version bumps update the changelog

A version bump SHALL update every user-visible version surface, including the client gem changelog, so the shipped documentation names the version being released.

#### Scenario: Bump updates the gem changelog

- **WHEN** the version is bumped from one release to the next
- **THEN** the gem changelog SHALL contain an entry for the new version
- **AND** the top entry SHALL NOT name an older version as unreleased
