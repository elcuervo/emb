# docker-build Specification

## Purpose
Specifies building and pushing multi-arch Docker images for emb targeting linux/amd64 and linux/arm64.

## Requirements

### Requirement: Multi-arch Docker image

The project SHALL provide a `Dockerfile` that builds a multi-arch Docker image for linux/amd64 and linux/arm64. The image SHALL include the `emb` server binary, the `emb-top` dashboard binary and the `emb-stress` load generator, the latter two built as static (CGo-free) binaries.

#### Scenario: Image builds for amd64

- **WHEN** `docker buildx build --platform linux/amd64` is run
- **THEN** the image contains the emb binary, the emb-top binary, the emb-stress binary, ONNX Runtime shared library, and CA certificates

#### Scenario: Image builds for arm64

- **WHEN** `docker buildx build --platform linux/arm64` is run
- **THEN** the image contains the emb binary, the emb-top binary, the emb-stress binary, and ONNX Runtime shared library compiled for aarch64

#### Scenario: emb-top runs from the image

- **WHEN** a container is started from the image against a running emb node
- **THEN** `/usr/local/bin/emb-top` starts and renders the dashboard

#### Scenario: emb-stress runs from the image

- **WHEN** a container is started from the image with a server configuration mounted against a running emb node
- **THEN** `/usr/local/bin/emb-stress` drives load against that node and reports the run's levels

### Requirement: Docker push to elcuervo/emb

The project SHALL provide a `just docker-push` target that builds and pushes the multi-arch image.

#### Scenario: Push builds and pushes both architectures

- **WHEN** user runs `just docker-push`
- **THEN** the image is built for both linux/amd64 and linux/arm64 and pushed to Docker Hub as `elcuervo/emb:latest` and `elcuervo/emb:<git-sha>`

#### Scenario: Push warns if not authenticated

- **WHEN** user runs `just docker-push` without being logged into Docker Hub
- **THEN** the build fails with a clear authentication error

### Requirement: Runtime dependency comes from a live, pinned source

The Docker image build SHALL obtain ONNX Runtime from a source that resolves at build time and SHALL pin the installed version to the repository's declared runtime version. A build SHALL fail rather than silently substitute a different version.

#### Scenario: Runtime download resolves

- **WHEN** the image is built for any supported architecture
- **THEN** the ONNX Runtime artifact download SHALL succeed
- **AND** the installed runtime version SHALL equal the version declared by the repository

#### Scenario: Version drift is rejected

- **WHEN** the image build requests a runtime version that differs from the repository's declared version
- **THEN** the build SHALL fail naming both versions

### Requirement: Image builds are exercised in CI

CI SHALL build the server image and the DNS image when their inputs change, so a broken image build fails a pull request rather than a release.

#### Scenario: Dockerfile change builds the images

- **WHEN** a pull request changes a Dockerfile or one of its build inputs
- **THEN** CI SHALL build the affected image for the architectures the release publishes
- **AND** the job SHALL fail if the build fails

#### Scenario: Unaffected change skips the job cleanly

- **WHEN** a pull request changes no image input
- **THEN** the image-build job SHALL be skipped without leaving a required check pending

### Requirement: Every release tag produces an image tag

A release build SHALL push at least one image tag for every release tag, including a tag whose version carries a prerelease suffix. The version tag SHALL be the tag name with any leading `v` removed, and the `latest` tag SHALL be pushed only for a stable tag.

#### Scenario: Prerelease tag pushes its version only

- **WHEN** the release tag is `v0.5.0.pre1`
- **THEN** the pushed image SHALL include the tag `0.5.0.pre1`
- **AND** it SHALL NOT include `latest`

#### Scenario: Stable tag pushes version and latest

- **WHEN** the release tag is `v0.5.0`
- **THEN** the pushed image SHALL include the tags `0.5.0` and `latest`

#### Scenario: Empty tag set fails before the push

- **WHEN** tag derivation produces no tag for the release tag
- **THEN** the workflow SHALL fail before pushing, naming the tag it could not derive
