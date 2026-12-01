# Spec Delta

## ADDED Requirements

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
