# standalone-distribution

## Purpose

Specifies the standalone platform tarballs published as GitHub Release assets, the unified naming convention, the install script, and macOS binary linking requirements.

## Requirements

### Requirement: Self-contained platform tarballs

Each supported platform SHALL have a self-contained tarball published as a GitHub Release asset containing the `emb` server binary, the `emb-top` dashboard binary, the `emb-stress` load generator, and the runtime dependency `libonnxruntime`.

#### Scenario: Linux amd64 tarball is self-contained

- **GIVEN** a Linux amd64 release tarball `emb_<version>_linux_amd64.tar.gz`
- **WHEN** extracted to an empty directory
- **THEN** the directory SHALL contain `emb`, `emb-top`, `emb-stress` and `libonnxruntime.so*`
- **AND** `./emb` SHALL run without any additional libraries installed

#### Scenario: macOS arm64 tarball is self-contained

- **GIVEN** a macOS arm64 release tarball `emb_<version>_darwin_arm64.tar.gz`
- **WHEN** extracted to an empty directory
- **THEN** the directory SHALL contain `emb`, `emb-top`, `emb-stress` and `libonnxruntime.dylib`
- **AND** `./emb` SHALL run without any additional libraries installed

#### Scenario: Linux arm64 tarball is self-contained

- **GIVEN** a Linux arm64 release tarball `emb_<version>_linux_arm64.tar.gz`
- **WHEN** extracted to an empty directory
- **THEN** the directory SHALL contain `emb`, `emb-top`, `emb-stress` and `libonnxruntime.so*`
- **AND** `./emb` SHALL run without any additional libraries installed

#### Scenario: The dashboard and the load generator need no runtime library

- **GIVEN** an extracted release tarball whose `libonnxruntime*` members have been removed
- **WHEN** `./emb-top -version` and `./emb-stress -version` are run
- **THEN** both SHALL print their version and exit 0

#### Scenario: The packaged load generator drives a node

- **GIVEN** an extracted release tarball and a node started from the same tarball
- **WHEN** `./emb-stress -config <config> -target <node address>` is run
- **THEN** it SHALL drive load against that node and report the run's levels

### Requirement: Unified naming convention

All release tarballs SHALL follow the naming convention `emb_<version>_<os>_<arch>.tar.gz`.

#### Scenario: Tarball naming

- **GIVEN** a release tagged `v0.1.0`
- **WHEN** the release workflow runs for all three platforms
- **THEN** the following assets SHALL exist:
  - `emb_0.1.0_linux_amd64.tar.gz`
  - `emb_0.1.0_linux_arm64.tar.gz`
  - `emb_0.1.0_darwin_arm64.tar.gz`

### Requirement: Install script

An install script SHALL exist at `install.sh` in the repository root. It SHALL:
- Detect the user's platform (OS + architecture)
- Resolve the latest GitHub release
- Download the matching tarball
- Extract `emb`, `emb-top`, `emb-stress` (and `libonnxruntime` where bundled) to the install directory
- Report the binaries it placed

#### Scenario: Install on macOS arm64

- **WHEN** the script runs on macOS arm64
- **THEN** it SHALL download `emb_<version>_darwin_arm64.tar.gz`
- **AND** place `emb`, `emb-top` and `emb-stress` in the install directory

#### Scenario: Install to custom directory

- **WHEN** the `EMB_INSTALL_DIR` environment variable is set
- **THEN** the script SHALL extract to `$EMB_INSTALL_DIR` instead of the default `/usr/local/bin`

#### Scenario: Unsupported platform

- **WHEN** the script runs on an unsupported platform (e.g., Windows, FreeBSD, Darwin x86_64)
- **THEN** it SHALL print an error and exit with code 1

### Requirement: macOS binary uses @loader_path

The macOS binary SHALL use `@loader_path` to find `libonnxruntime.dylib` so it resolves relative to the binary's own directory.

#### Scenario: Binary finds ORT when co-located

- **GIVEN** a macOS release binary
- **WHEN** `otool -L emb` is run
- **THEN** the `libonnxruntime.dylib` entry SHALL reference `@loader_path/libonnxruntime.dylib`

### Requirement: Published artifacts are smoke-tested

Every published release artifact SHALL be downloaded and executed after the release build, and the release SHALL fail if an artifact cannot start or reports a version other than the release tag. Verification SHALL complete before any gem-publish job starts, so a broken artifact never ships beside a published gem.

#### Scenario: Tarball starts and reports its tag

- **WHEN** a release build publishes a tarball
- **THEN** the workflow SHALL extract it, run `emb -version`, and assert the reported version equals the tag

#### Scenario: A broken artifact fails the release

- **WHEN** an artifact fails to start or reports the wrong version
- **THEN** the release SHALL fail before the gem-publish jobs run

#### Scenario: Verification gates gem publication

- **WHEN** artifact verification fails while the image build succeeds
- **THEN** neither gem-publish job SHALL start

### Requirement: Release checksums are published and verified

Each release SHALL publish a checksum manifest covering every tarball, and the install script SHALL verify the downloaded tarball against it before extraction.

#### Scenario: Install verifies the download

- **WHEN** the install script downloads a tarball
- **THEN** it SHALL verify the tarball's checksum against the published manifest
- **AND** it SHALL abort without extracting on a mismatch

#### Scenario: Release without a manifest fails closed

- **WHEN** the resolved release has no checksum manifest
- **THEN** the install script SHALL fail with a clear error unless the user explicitly opts out of verification

### Requirement: Linux binary resolves a co-located runtime

A Linux `emb` binary SHALL locate `libonnxruntime.so*` placed beside the executable and SHALL prefer it over a runtime found on the loader path, so a tarball extracted into an arbitrary directory runs its bundled runtime deterministically. `-ort-lib` SHALL accept either the shared library file or a directory containing the platform's library names, and SHALL take precedence over both.

#### Scenario: Extracted Linux tarball runs

- **WHEN** a Linux tarball is extracted into an empty directory
- **AND** `./emb -version` is run from that directory
- **THEN** the command SHALL succeed without `LD_LIBRARY_PATH` or a system runtime install

#### Scenario: Co-located runtime beats the loader path

- **WHEN** a runtime exists both beside the executable and on the loader path
- **THEN** the binary SHALL load the co-located one

#### Scenario: Explicit runtime path still wins

- **WHEN** `-ort-lib` names a directory containing the runtime
- **THEN** the binary SHALL load the runtime from that directory
- **AND** it SHALL take precedence over the co-located copy

#### Scenario: Explicit runtime file is accepted

- **WHEN** `-ort-lib` names the shared library file itself
- **THEN** the binary SHALL load that file

#### Scenario: Missing runtime is reported clearly

- **WHEN** no runtime can be found beside the binary or on the loader path
- **THEN** startup SHALL fail with an error naming the searched locations and the `-ort-lib` remedy
