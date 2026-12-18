# Spec Delta

## ADDED Requirements

### Requirement: Cached models must be complete before boot
When `model_repo` uses a cached ONNX graph, the server SHALL verify locally required tokenizer and ONNX external-data artifacts before treating the model as ready. It SHALL repair absent required artifacts from the configured repository, preserve valid existing files, and surface non-absence filesystem or transfer failures. A model that requires no tokenizer SHALL remain loadable without one.

#### Scenario: Cached text graph is missing its tokenizer
- **GIVEN** a repository-backed text model has a locally cached graph but no required tokenizer file
- **WHEN** the model starts after an earlier interrupted supporting-file transfer
- **THEN** the missing tokenizer SHALL be fetched before the model serves text
- **AND** the existing graph SHALL NOT be downloaded again

#### Scenario: Cached split graph is missing weights
- **GIVEN** a locally cached graph references an external initializer that is absent beside it
- **WHEN** the repository-backed model starts
- **THEN** its missing external-data artifact SHALL be fetched or model loading SHALL fail naming it
- **AND** the graph alone SHALL NOT be treated as a complete model

#### Scenario: Cached image-only model has no tokenizer
- **WHEN** a valid repository-backed image-only model has a cached graph and intentionally no tokenizer
- **THEN** it SHALL load without an unnecessary tokenizer download

#### Scenario: Quantized cached model keeps its selected graph
- **WHEN** a model has a cached pre-quantized ONNX artifact and no fp32 `model.onnx`
- **THEN** the selected quantized graph SHALL remain the one loaded and supporting artifacts SHALL be repaired only when required

#### Scenario: Required supporting-file transfer fails
- **WHEN** repair of a missing required tokenizer or external-data artifact encounters a timeout, HTTP failure, or inaccessible local path
- **THEN** loading SHALL fail with the cause and SHALL NOT publish a ready model
