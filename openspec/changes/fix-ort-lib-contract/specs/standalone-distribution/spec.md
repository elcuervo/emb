# Spec Delta

## MODIFIED Requirements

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
