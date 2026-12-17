# aws-gpu-deployment Specification

## Purpose
Provides reproducible CUDA container builds and AWS GPU deployment guidance so `emb` can run on NVIDIA GPU instances (EC2/ECS/EKS) without bespoke runtime assembly.

## Requirements

### Requirement: CUDA server container image

The repository SHALL provide a CUDA server image build definition for linux/amd64 that installs the pinned ONNX Runtime GPU package and matching CUDA/cuDNN runtime libraries, builds the `emb` server (with the existing static helper binaries where the image contract requires them), and runs as a RESP service without bundling NVIDIA drivers. The CUDA image SHALL use the same `ORT_VERSION` and `TOKENIZERS_VERSION` pins from `.github/versions.env` as the CPU image, and SHALL fail the build when a caller requests a mismatched ONNX Runtime version.

The image SHALL expose the RESP listener port and accept the existing `-config` model configuration; model files and config SHALL be mountable from a volume or copied into the image. The image SHALL include a health/readiness mechanism usable by ECS/EKS that does not require an HTTP inference API.

#### Scenario: CUDA image resolves pinned runtime versions

- **WHEN** the CUDA image is built with the repository's `.github/versions.env` pins
- **THEN** the builder downloads the matching ONNX Runtime GPU package and CUDA/cuDNN runtime packages
- **AND** the runtime image contains the `emb` binary and required shared libraries
- **AND** `emb -version` runs inside the image

#### Scenario: Version drift fails the CUDA build

- **WHEN** a caller passes an `ORT_VERSION` that differs from `.github/versions.env`
- **THEN** the CUDA image build fails before producing an image and names both versions

#### Scenario: CUDA image runs a RESP server

- **WHEN** the CUDA image is started on a host with a mounted config and model files
- **THEN** it starts an `emb` RESP listener on the configured address/port
- **AND** a RESP `PING`/`EMB` request succeeds once the model is ready

### Requirement: CUDA image CI coverage

CI SHALL build the CUDA image whenever its build definition or its runtime-version/source inputs change, so a broken CUDA download, base image, or compile fails a pull request rather than a release. CPU multi-arch image builds SHALL remain covered by the existing image-build requirements.

#### Scenario: CUDA image definition change triggers build

- **WHEN** a pull request changes `Dockerfile.cuda`, `.github/versions.env`, or CUDA build inputs
- **THEN** CI builds the CUDA image and fails the job if the build fails

#### Scenario: Unrelated change skips the CUDA image job

- **WHEN** a pull request changes no CUDA image input
- **THEN** the CUDA image job is skipped without leaving a required check pending

### Requirement: AWS GPU deployment fixtures and guidance

The repository SHALL document and provide example deployment configuration for running the CUDA image on AWS EC2 GPU instances, ECS, and EKS. The examples SHALL expose the RESP port through a TCP-capable load balancer or service (for example NLB) rather than an HTTP-only endpoint, SHALL identify GPU instance families and NVIDIA container runtime/device-plugin prerequisites, and SHALL show a configuration that selects `execution_provider: auto` or `cuda`, mounts model files, and sets a readiness probe that checks the RESP service or model readiness.

The documentation SHALL state the boundary clearly: these are RESP TCP deployments, not Amazon SageMaker AI managed endpoints, and the AWS deployment guidance SHALL NOT require HTTP `/ping` or `/invocations` endpoints.

#### Scenario: EKS GPU deployment example

- **WHEN** an operator follows the EKS example on a GPU node pool
- **THEN** the example schedules the CUDA image with GPU resource limits, mounts model/config data, exposes the RESP port through a TCP service, and documents the NVIDIA device plugin prerequisite

#### Scenario: ECS GPU task example

- **WHEN** an operator follows the ECS example on a GPU EC2 capacity provider
- **THEN** the task definition requests GPU resources, mounts model/config data, exposes the RESP port to a TCP NLB, and uses a health check that does not require HTTP inference endpoints

#### Scenario: CPU/Graviton images remain available

- **WHEN** an operator needs CPU-only deployment on AWS
- **THEN** the documentation points to the existing multi-arch CPU image and notes Graviton/arm64 support alongside the CUDA x86_64 image
