# Spec Delta

## ADDED Requirements

### Requirement: Optional independent image ONNX graph

A model's `image:` block SHALL accept an optional `onnx` path. When set, image sessions SHALL load that graph while text sessions continue to use the model's top-level `onnx` graph. When absent, image sessions SHALL continue to use the top-level `onnx` graph. The configured image graph SHALL be validated at load (readable graph, expected inputs/outputs, preprocessing resolution) and its preprocessing metadata SHALL prefer files beside the image graph (`preprocessor_config.json`, model `config.json`) before the model's top-level graph metadata. The image graph SHALL honor the same resolved execution provider and GPU session sizing as the rest of the model, and the existing dual-encoder dimension check, image cache keys, and output handling SHALL remain in effect.

#### Scenario: Split SigLIP2 text and vision graphs load

- **WHEN** a config sets `onnx: ./models/siglip2/text_model.onnx`, `image.onnx: ./models/siglip2/vision_model.onnx`, `dim: 768`, `image.preset: siglip`, and matching outputs
- **THEN** text requests run the text graph and image requests run the vision graph
- **AND** both return vectors of the configured dimension and the model passes the dual-encoder pairing check

#### Scenario: Missing image graph fails load

- **WHEN** a model declares `image.onnx` pointing to a missing or unreadable file
- **THEN** model loading fails with an error naming the model and image graph path

#### Scenario: Absent image graph keeps shared-graph behavior

- **WHEN** a model declares an `image:` block without `image.onnx`
- **THEN** image sessions load from the top-level `onnx` graph exactly as before

#### Scenario: Independent image graph uses CUDA provider

- **WHEN** a split-graph model resolves to `execution_provider: cuda`
- **THEN** both text and image sessions are opened with the CUDA provider
- **AND** image session count follows GPU provider sizing unless `workers` is explicitly set
