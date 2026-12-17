# model-loading Specification

## Purpose
Specifies model configuration from YAML and downloading model repositories over HTTP.

## Requirements

### Requirement: Model configuration from YAML

The server SHALL load model configurations from a YAML file at startup. Only the model name and `onnx` path (or `model_repo`) are required. All other fields have sensible defaults or are auto-detected from the ONNX graph and tokenizer config:

```yaml
listen: ":6379"
models:
  <name>:
    onnx: /path/to/model.onnx          # required (or model_repo)
    model_repo: huggingface/model-id    # optional: auto-download from HF Hub
    tokenizer: /path/to/tokenizer.json  # inferred from onnx dir; optional for image-only models
    dim: 768                            # inferred from ONNX output shape
    max_length: 256                     # inferred from config.json
    pooling: mean                       # inferred from output rank: mean or none
    normalize: true                     # default: true
    output_tensor: last_hidden_state    # inferred from ONNX available outputs
    preload: false                      # default: false (lazy load)
    workers: 0                          # default: 0 (auto-tune by RAM)
    execution_provider: auto            # default: auto | cpu | cuda
    cuda_device_id: 0                   # default: 0
```

A model that serves only images — it declares an `image:` block and no tokenizer file exists beside its graph — SHALL load without a tokenizer. Text-only models SHALL still require one, and a command that needs text on an image-only model SHALL fail with an error naming the model and the missing tokenizer rather than a generic load failure. A model that does not declare an `image:` block and has no resolvable tokenizer SHALL fail model loading, as before.

#### Scenario: Minimal config loads correctly

- **WHEN** server starts with a config containing only `onnx` path per model
- **THEN** `dim` is read from ONNX graph, `max_length` from tokenizer config, `pooling` inferred from output rank, `normalize` defaults to `true`, `output_tensor` detected from available ONNX outputs

#### Scenario: Fully specified config still works

- **WHEN** server starts with a config containing all explicit fields
- **THEN** all explicit values are used

#### Scenario: Config with preload and workers parsed correctly

- **WHEN** server starts with config containing `preload: true` and `workers: 4`
- **THEN** the model is loaded at startup with exactly 4 workers

#### Scenario: Config without preload defaults to lazy

- **WHEN** server starts with config that omits `preload`
- **THEN** the model is registered but not loaded until the first EMB request

#### Scenario: Model loads with tokenizer path

- **WHEN** a config specifies `tokenizer: /path/to/tokenizer.json`
- **THEN** the tokenizer is loaded via `daulet/tokenizers` instead of the hand-rolled implementation
- **THEN** behavior is identical for all previously supported WordPiece and BPE models

#### Scenario: Image-only model loads without a tokenizer

- **WHEN** a model declares an `image:` block whose directory carries no `tokenizer.json`
- **THEN** the model loads, serves image commands, and reports its outputs, without a tokenizer being required

#### Scenario: Text on an image-only model fails clearly

- **WHEN** a client sends a text embedding command for an image-only model
- **THEN** the server replies with an error naming the model and the missing tokenizer, and does not attempt inference

#### Scenario: Text model without a tokenizer still fails at load

- **WHEN** a model declares no `image:` block and its tokenizer file cannot be found
- **THEN** model loading fails with an error naming the model and the tokenizer path

### Requirement: Model repository download

The `model_repo` field SHALL download pre-converted ONNX models via the HuggingFace Hub HTTP API. The downstream behavior is unchanged: downloaded files are saved to the configured `onnx` path and loaded by the pipeline.

#### Scenario: model_repo works without Python

- **WHEN** `model_repo` is set in config
- **THEN** the download does NOT require Python, `optimum-cli`, or any shell command
- **THEN** it uses standard Go `net/http` to download model files

#### Scenario: Downloaded files identical to cached

- **WHEN** a model downloaded via the new HTTP path is loaded
- **THEN** the ONNX, tokenizer, and config files are fully compatible with the existing pipeline

### Requirement: Scripted inference configuration

`ModelConfig` SHALL support `script_workers` and `script_preload` keys alongside the embedding-pool keys. `script_workers` bounds parallel scripted sessions for the model: unset/0 auto-tunes by RAM and model size, explicit N creates exactly N (minimum 1). `script_preload: true` SHALL warm the model's scripted session and tokenizer at load time instead of on first script evaluation.

#### Scenario: Explicit script workers parsed and applied

- **WHEN** a model declares `script_workers: 2`
- **THEN** exactly 2 scripted sessions exist for the model once scripted evaluation begins

#### Scenario: Script preload at startup

- **WHEN** a model declares `script_preload: true`
- **THEN** the scripted session and tokenizer are created during model loading, and the first `EMB.EVSHA` request does not pay session-creation latency

### Requirement: Execution-provider and GPU model configuration

`ModelConfig` SHALL support `execution_provider` (`auto` default, `cpu`, or `cuda`), `cuda_device_id` (default `0`), `batch_determinism_tolerance` (default provider-dependent, see `batch-determinism`), and an optional `image.onnx` path. Invalid values SHALL fail configuration loading with the model name and field in the error. The corresponding CLI flags (`-model-execution-provider`, `-model-cuda-device-id`, `-model-batch-determinism-tolerance`, and `-model-image-onnx`) SHALL populate the same fields for models supplied through CLI model configuration.

#### Scenario: Automatic provider defaults to auto

- **WHEN** a model omits `execution_provider` and `cuda_device_id`
- **THEN** the effective configured provider is `auto` and device id is `0`

#### Scenario: Explicit provider fields parse

- **WHEN** a config declares `execution_provider: cuda`, `cuda_device_id: 0`, `batch_determinism_tolerance: 0.00001`, and `image.onnx: ./models/siglip2/vision_model.onnx`
- **THEN** all four values are retained on the loaded model configuration and accepted by validation

#### Scenario: Invalid provider settings fail validation

- **WHEN** a config declares an unknown `execution_provider`, a negative `cuda_device_id`, or a negative `batch_determinism_tolerance`
- **THEN** config loading fails naming the model and field

### Requirement: Provider and image graph participate in model fingerprint

The model fingerprint SHALL include the effective `execution_provider`, `cuda_device_id`, `batch_determinism_tolerance`, and the bytes/path identity of `image.onnx` when the image branch uses an independent graph. Changing any of these inputs SHALL change the fingerprint, and an unreadable configured image graph SHALL make fingerprinting fail rather than silently omit that input.

#### Scenario: Provider change changes fingerprint

- **WHEN** a model's `execution_provider` changes from `auto` to `cpu` or its tolerance changes
- **THEN** its model fingerprint changes
- **AND** a previously persisted snapshot tied to the old fingerprint is not treated as matching

#### Scenario: Image graph participates in fingerprint

- **WHEN** a model declares `image.onnx`
- **THEN** that graph's identity participates in the fingerprint
- **AND** an unreadable `image.onnx` produces a fingerprint error naming the file
