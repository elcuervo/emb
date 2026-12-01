# Spec Delta

## ADDED Requirements

### Requirement: Linux binary resolves a co-located runtime

A Linux `emb` binary SHALL locate `libonnxruntime.so*` placed beside the executable, so a tarball extracted into an arbitrary directory runs without a system-installed runtime or a loader configuration step.

#### Scenario: Extracted Linux tarball runs

- **WHEN** a Linux tarball is extracted into an empty directory
- **AND** `./emb -version` is run from that directory
- **THEN** the command SHALL succeed without `LD_LIBRARY_PATH` or a system runtime install

#### Scenario: Explicit runtime path still wins

- **WHEN** `-ort-lib` names a directory containing the runtime
- **THEN** the binary SHALL load the runtime from that directory
- **AND** it SHALL take precedence over the co-located copy

#### Scenario: Missing runtime is reported clearly

- **WHEN** no runtime can be found beside the binary or on the loader path
- **THEN** startup SHALL fail with an error naming the searched locations and the `-ort-lib` remedy
