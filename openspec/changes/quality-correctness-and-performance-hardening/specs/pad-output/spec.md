# Spec Delta

## ADDED Requirements

### Requirement: Batching preserves tokenizer attention masks
The embedding pipeline SHALL pass the attention mask supplied by the tokenizer to ONNX inference and use that same mask for attention-based pooling. It SHALL add zeroes only for positions newly padded while forming a batch. The existing `pad_output: true` all-one legacy mask contract SHALL remain unchanged.

#### Scenario: Explicit masked positions stay masked
- **WHEN** a tokenizer supplies token IDs with an attention mask containing a zero at an existing position
- **THEN** the batched ONNX input and mean pooling SHALL both treat that position as masked

#### Scenario: Batch-only padding stays masked
- **WHEN** a shorter unpadded encoding is batched with a longer encoding
- **THEN** newly appended positions SHALL have mask zero while the encoding's original mask values stay unchanged

#### Scenario: Legacy fixed-length padding is preserved
- **WHEN** a model uses `pad_output: true` with a text shorter than `max_length`
- **THEN** its tokenizer SHALL supply an all-one mask across the fixed-length input, including zero-valued trailing padding
- **AND** its returned embedding SHALL retain legacy SigLIP2 parity
